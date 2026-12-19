package quality

import (
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

const defaultMaxResults = 100

type historyClearResult struct {
	Deleted         int `json:"deleted"`
	Kept            int `json:"kept"`
	Archived        int `json:"archived,omitempty"`
	KeptForHandling int `json:"kept_for_handling,omitempty"`
}

type providerEvidenceRound struct{ rule, batch, group string }

func (r *Run) providerRound() providerEvidenceRound {
	s := r.Config.ManagedProbe
	if s == nil || s.ProviderMechanism != "group_disabled" || len(s.ProviderMembers) < 2 || r.Config.ScopeBatchID == "" || s.ProviderGroupID == "" {
		return providerEvidenceRound{}
	}
	return providerEvidenceRound{r.Config.RuleID, r.Config.ScopeBatchID, s.ProviderGroupID}
}

// A sibling may still need every answer after this worker has finished.
// Pending group intents point to the triggering run across restart and rule deletion.
func (en *Engine) protectProviderRoundLocked(held map[providerEvidenceRound]bool, r *Run) {
	key := r.providerRound()
	if key.batch == "" {
		return
	}
	d := en.managed[r.Config.AuthID]
	if r.CompletedAt == nil || en.active[r.ID] != nil ||
		d != nil && (d.RunID == r.ID || d.TriggerRunID == r.ID) && (d.State == "attention" || pendingCredentialAction(d.State) != "") {
		held[key] = true
	}
}

func (en *Engine) retainedPauseRulesLocked() map[string]bool {
	rules := make(map[string]bool)
	for _, d := range en.managed {
		if retainedPauseDisposition(d) && d.RuleID != "" {
			rules[d.RuleID] = true
		}
	}
	return rules
}

func (en *Engine) ruleHistoryEvidenceLocked() (confirmed, unresolved map[string]bool) {
	confirmed, unresolved = make(map[string]bool), make(map[string]bool)
	for _, d := range en.managed {
		var runs map[string]bool
		switch {
		case retainedPauseDisposition(d):
			runs = unresolved
		case errorPolicyDisabled(d).Code != "":
			runs = confirmed
		case activeDisposition(d) && d.State != "disabled" && d.State != "deleted":
			runs = unresolved
		default:
			continue
		}
		for _, id := range []string{d.RunID, d.TriggerRunID} {
			if id != "" {
				runs[id] = true
			}
		}
	}
	held := make(map[providerEvidenceRound]bool)
	pauseOwners := en.retainedPauseRulesLocked()
	for id, r := range en.runs {
		en.protectProviderRoundLocked(held, r)
		if pauseOwners[r.Config.RuleID] {
			unresolved[id] = true
		}
	}
	if len(held) != 0 {
		for id, r := range en.runs {
			if held[r.providerRound()] {
				unresolved[id] = true
			}
		}
	}
	return confirmed, unresolved
}

// Confirmed actions keep their recovery snapshot independently of run history.
// An outstanding write still needs its complete run and audit for reconciliation.
func (en *Engine) handlingEvidenceLocked(run *Run) bool {
	d := en.managed[run.Config.AuthID]
	if (retainedPauseDisposition(d) || errorPolicyDisabled(d).Code != "" || activeDisposition(d) && d.State == "attention") &&
		(d.RunID == run.ID || d.TriggerRunID == run.ID) {
		return true
	}
	return en.active[run.ID] != nil || (activeDisposition(d) && d.State != "disabled" && d.State != "deleted" && d.RunID == run.ID)
}

func (en *Engine) clearRuleHistory() (historyClearResult, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	var result historyClearResult
	if err := en.mutableLocked(); err != nil {
		return result, err
	}
	drop, cleared, liveBatches := map[string]bool{}, map[string]bool{}, map[string]bool{}
	archive := map[string]*Run{}
	confirmed, unresolved := en.ruleHistoryEvidenceLocked()
	for id, run := range en.runs {
		if run.Source != "scheduled_probe" {
			continue
		}
		r := en.rules[run.Config.RuleID]
		active := run.CompletedAt == nil || en.active[id] != nil
		handling := unresolved[id] || (r != nil && (r.ActionID != "" || r.BlockedAuthID != ""))
		if run.HistoryCleared {
			cleared[id] = true
			if !active && !handling && !confirmed[id] {
				drop[id] = true
			}
		} else if active || handling {
			liveBatches[run.Config.ScopeBatchID] = true
			result.Kept++
			if !active {
				result.KeptForHandling++
			}
		} else {
			cleared[id] = true
			if confirmed[id] {
				next := cloneRun(run)
				next.HistoryCleared = true
				archive[id] = next
				result.Archived++
			} else {
				drop[id] = true
				result.Deleted++
			}
		}
	}
	updates := en.clearedRuleLinks(cleared, liveBatches)
	if len(drop) == 0 && len(archive) == 0 && len(updates) == 0 {
		return result, nil
	}
	err := en.store.Write(func(tx *bolt.Tx) error {
		for id, run := range archive {
			if err := pruneRunResponses(tx, id, nil); err != nil {
				return err
			}
			if err := put(tx, "runs", id, run); err != nil {
				return err
			}
		}
		for id, r := range updates {
			if err := put(tx, "rules", id, r); err != nil {
				return err
			}
		}
		if err := deleteRuleRecords(tx, drop, "", nil, nil); err != nil {
			return err
		}
		return en.clearDispatchResultLinks(tx, cleared, liveBatches, nil)
	})
	if err != nil {
		return historyClearResult{}, err
	}
	for id := range drop {
		delete(en.runs, id)
	}
	for id, run := range archive {
		en.runs[id] = run
	}
	for id, r := range updates {
		*en.rules[id] = *r
	}
	return result, nil
}

func (en *Engine) clearedRuleLinks(cleared, liveBatches map[string]bool) map[string]*Rule {
	updates := map[string]*Rule{}
	for id, r := range en.rules {
		clearBatch := r.LastScopeBatch != "" && !liveBatches[r.LastScopeBatch]
		removed := func(d ScopeSkipDetail) bool { return cleared[d.RunID] }
		summary := r.LastScopeDispatch
		clearLinks := summary != nil && (slices.ContainsFunc(summary.Details, removed) || slices.ContainsFunc(summary.OutOfScopeDetails, removed))
		if !cleared[r.LastRun] && !clearBatch && !clearLinks {
			continue
		}
		n := cloneRule(r)
		if cleared[r.LastRun] {
			n.LastRun = ""
		}
		if clearBatch {
			n.LastScopeBatch = ""
		}
		if clearLinks {
			for _, details := range [][]ScopeSkipDetail{n.LastScopeDispatch.Details, n.LastScopeDispatch.OutOfScopeDetails} {
				for i := range details {
					if removed(details[i]) {
						details[i].RunID = ""
					}
				}
			}
		}
		updates[id] = n
	}
	return updates
}

// Clear only navigation into deleted or archived results. The original counts,
// command hash and completion time still describe the accepted dispatch.
func (en *Engine) clearDispatchResultLinks(tx *bolt.Tx, cleared, visibleBatches map[string]bool, owners map[string]string) error {
	commands := tx.Bucket([]byte(ruleCommandsBucket))
	if commands == nil {
		return nil
	}
	var updates []*ruleCommandRecord
	if err := commands.ForEach(func(_, raw []byte) error {
		var cmd ruleCommandRecord
		if err := json.Unmarshal(raw, &cmd); err != nil {
			return err
		}
		if cmd.Kind != "run" || cmd.State != "completed" || cmd.Result == nil {
			return nil
		}
		if en.trimDispatchLinks(&cmd, cleared, visibleBatches) {
			updates = append(updates, &cmd)
		}
		if owners != nil {
			if id := cmd.Result.RunID; id != "" {
				owners[id] = cmd.Key
			}
			if id := cmd.Result.BatchID; id != "" {
				owners[id] = cmd.Key
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, cmd := range updates {
		if err := put(tx, ruleCommandsBucket, cmd.Key, cmd); err != nil {
			return err
		}
	}
	return nil
}

func (en *Engine) trimDispatchLinks(cmd *ruleCommandRecord, cleared, visibleBatches map[string]bool) bool {
	res := cmd.Result
	visible := func(id string) bool {
		run := en.runs[id]
		return run != nil && !run.HistoryCleared && !cleared[id]
	}
	changed := false
	if res.RunID != "" && !visible(res.RunID) {
		res.RunID, changed = "", true
	}
	if res.BatchID != "" && !visibleBatches[res.BatchID] {
		res.BatchID, changed = "", true
	}
	for _, details := range [][]ScopeSkipDetail{res.SkipDetails, res.PreflightDetails, res.OutOfScopeDetails} {
		for i := range details {
			if id := details[i].RunID; id != "" && !visible(id) {
				details[i].RunID, changed = "", true
			}
		}
	}
	if changed {
		cmd.ResultsCleared = res.RunID == "" && res.BatchID == ""
	}
	return changed
}

// The run carries the key of the dispatch that admitted it. Retention only
// looks up affected receipts, irrespective of the number of past commands.
func (en *Engine) retireRunLinks(tx *bolt.Tx, ids []string) (map[string]*Rule, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	cleared, keys := make(map[string]bool, len(ids)), map[string]bool{}
	for _, id := range ids {
		cleared[id] = true
		if r := en.runs[id]; r != nil && r.dispatchCommand != "" {
			keys[r.dispatchCommand] = true
		}
	}
	visibleBatches := map[string]bool{}
	for id, r := range en.runs {
		if !cleared[id] && !r.HistoryCleared && r.Config.ScopeBatchID != "" {
			visibleBatches[r.Config.ScopeBatchID] = true
		}
	}
	updates := en.clearedRuleLinks(cleared, visibleBatches)
	for id, r := range updates {
		if err := put(tx, "rules", id, r); err != nil {
			return nil, err
		}
	}
	for key := range keys {
		var cmd ruleCommandRecord
		commands := tx.Bucket([]byte(ruleCommandsBucket))
		if commands == nil {
			return nil, fmt.Errorf("incomplete quality store: missing dispatch receipts")
		}
		if err := json.Unmarshal(commands.Get([]byte(key)), &cmd); err != nil {
			return nil, err
		}
		if cmd.Key != key || cmd.Kind != "run" || cmd.State != "completed" || cmd.Result == nil {
			return nil, fmt.Errorf("incomplete quality store: invalid dispatch receipt")
		}
		if en.trimDispatchLinks(&cmd, cleared, visibleBatches) {
			if err := put(tx, ruleCommandsBucket, key, &cmd); err != nil {
				return nil, err
			}
		}
	}
	return updates, nil
}

func deleteRuleRecords(tx *bolt.Tx, drop map[string]bool, deletedRule string, keepRuns, keepActions map[string]bool) error {
	for id := range drop {
		if err := deleteQualityTaskRow(tx, "runs", id); err != nil {
			return err
		}
	}
	b := tx.Bucket([]byte("audit"))
	var keys []string
	if err := b.ForEach(func(k, v []byte) error {
		var a Audit
		if err := json.Unmarshal(v, &a); err != nil {
			return err
		}
		if !keepRuns[a.RunID] && !keepActions[a.ActionID] && (drop[a.RunID] || deletedRule != "" && a.RuleID == deletedRule) {
			keys = append(keys, string(k))
		}
		return nil
	}); err != nil {
		return err
	}
	for _, k := range keys {
		if err := b.Delete([]byte(k)); err != nil {
			return err
		}
	}
	return nil
}

func prepareResultLimit(in, old *Rule) error {
	if in.RetentionDays != 0 && (old == nil || old.RetentionDays != in.RetentionDays) {
		return fmt.Errorf("invalid_request: use max_results instead of retention_days")
	}
	if in.RetentionMode == "" && in.MaxResults == 0 && old != nil {
		in.RetentionMode = old.RetentionMode
	}
	switch in.RetentionMode {
	case "manual":
		if in.MaxResults != 0 {
			return fmt.Errorf("invalid_request: manual retention cannot specify max_results")
		}
		in.RetentionDays = 0
		return nil
	case "", "count":
	default:
		return fmt.Errorf("invalid_request: unknown retention_mode")
	}
	if in.MaxResults == 0 {
		switch {
		case old != nil && old.MaxResults > 0:
			in.MaxResults = old.MaxResults
		case old != nil && old.RetentionDays > 0 && in.RetentionMode == "":
			in.RetentionDays = old.RetentionDays
			return nil
		default:
			in.MaxResults = defaultMaxResults
		}
	}
	if in.MaxResults < 1 || in.MaxResults > 200 {
		return fmt.Errorf("invalid_request: max_results must be 1..200")
	}
	in.RetentionDays = 0
	return nil
}

// Each account in a dynamic rule has its own result window. Keep sample ordinals
// stable across a partially retained round so a stale review cannot hit another sample.
func (en *Engine) pruneResultCountsLocked(ruleID string, authIDs ...string) error {
	type key struct{ rule, auth string }
	groups := make(map[key][]*Run)
	held := make(map[providerEvidenceRound]bool)
	pauseOwners := en.retainedPauseRulesLocked()
	wanted := make(map[string]bool, len(authIDs))
	for _, id := range authIDs {
		if id != "" {
			wanted[id] = true
		}
	}
	for _, r := range en.runs {
		en.protectProviderRoundLocked(held, r)
		if r.Source != "scheduled_probe" || r.HistoryCleared || r.CompletedAt == nil || r.Status == "running" || r.Status == "queued" || (ruleID != "" && r.Config.RuleID != ruleID) || (len(wanted) != 0 && !wanted[r.Config.AuthID]) {
			continue
		}
		rule := en.rules[r.Config.RuleID]
		if rule == nil || rule.MaxResults < 1 || pauseOwners[rule.ID] || rule.ActionID != "" || rule.BlockedAuthID != "" {
			continue
		}
		k := key{r.Config.RuleID, r.Config.AuthID}
		groups[k] = append(groups[k], r)
	}
	var drops []string
	var trims []*Run
	for k, list := range groups {
		rule := en.rules[k.rule]
		remaining := rule.MaxResults
		sort.Slice(list, func(i, j int) bool {
			// The committed last-run link establishes completion order even
			// when the clock repeats or moves backwards.
			iLast, jLast := list[i].ID == rule.LastRun, list[j].ID == rule.LastRun
			if iLast != jLast {
				return iLast
			}
			if list[i].CompletedAt.Equal(*list[j].CompletedAt) {
				return list[i].ID > list[j].ID
			}
			return list[i].CompletedAt.After(*list[j].CompletedAt)
		})
		for _, r := range list {
			weight := max(1, len(r.Samples)) // An unsuccessful run without a sample is one diagnostic result.
			switch {
			case remaining >= weight:
				remaining -= weight
			case en.handlingEvidenceLocked(r) || held[r.providerRound()]:
				remaining = 0
			case remaining == 0:
				drops = append(drops, r.ID)
			default:
				n, err := trimResultWindow(r, remaining)
				if err != nil {
					return err
				}
				trims = append(trims, n)
				remaining = 0
			}
		}
	}
	if len(trims) == 0 && len(drops) == 0 {
		return nil
	}
	var rules map[string]*Rule
	if err := en.store.Write(func(tx *bolt.Tx) error {
		for _, r := range trims {
			if err := pruneRunResponses(tx, r.ID, r); err != nil {
				return err
			}
			if err := put(tx, "runs", r.ID, r); err != nil {
				return err
			}
		}
		for _, id := range drops {
			if err := deleteQualityTaskRow(tx, "runs", id); err != nil {
				return err
			}
		}
		var err error
		rules, err = en.retireRunLinks(tx, drops)
		return err
	}); err != nil {
		return err
	}
	for id, r := range rules {
		*en.rules[id] = *r
	}
	for _, r := range trims {
		en.runs[r.ID] = r
	}
	for _, id := range drops {
		delete(en.runs, id)
	}
	return nil
}

// Copy the retained answers and their original review positions. Controls run
// first, so controls for unreached subjects and surviving duplicate slots stay.
func trimResultWindow(r *Run, keep int) (*Run, error) {
	removed := len(r.Samples) - keep
	if r.PrunedSamples < 0 || r.PrunedSamples > math.MaxInt-removed {
		return nil, fmt.Errorf("unavailable: stored sample ordinals exceed the supported range")
	}
	next := *r
	next.Samples = slices.Clone(r.Samples[removed:])
	next.Controls = nil
	next.PrunedSamples += removed
	next.PrunedSlots = make([]SampleSlot, len(r.PrunedSlots), len(r.PrunedSlots)+removed)
	copy(next.PrunedSlots, r.PrunedSlots)
	var removedControls map[SampleSlot]struct{}
	if len(r.Controls) != 0 {
		removedControls = make(map[SampleSlot]struct{}, removed)
	}
	for _, s := range r.Samples[:removed] {
		slot := SampleSlot{Model: s.Model, Index: s.Index}
		next.PrunedSlots = append(next.PrunedSlots, slot)
		if removedControls != nil {
			removedControls[slot] = struct{}{}
		}
	}
	if removedControls != nil {
		for _, s := range next.Samples {
			delete(removedControls, SampleSlot{Model: s.Model, Index: s.Index})
		}
		for _, s := range r.Controls {
			if _, removed := removedControls[SampleSlot{Model: s.Model, Index: s.Index}]; !removed {
				next.Controls = append(next.Controls, s)
			}
		}
	}
	return &next, nil
}
