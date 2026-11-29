package quality

import (
	"context"
	"encoding/hex"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

const ruleRevocationsBucket = "rule_revocations_v1"
const ruleDeletionBucketsKey = "rule_deletion_buckets_v1"
const ruleLifecycleMigrationKey = "rule_lifecycle_migration_v1"

type ruleDeletionProgress struct {
	Stage         string `json:"stage"`
	WaitingReason string `json:"waiting_reason,omitempty"`
	PendingRuns   int    `json:"pending_runs,omitempty"`
	PendingWrites int    `json:"pending_writes,omitempty"`
}

func ruleDeleting(r *Rule) bool { return r != nil && r.DeletionCommandID != "" }

func dispositionOwnsRule(d *CredentialDisposition, id string) bool {
	return d != nil && id != "" && (d.RuleID == id || d.AnswerOwnerRuleID == id || d.ErrorSource != nil && d.ErrorSource.RuleID == id)
}

func ordinaryRuleHandling(d *CredentialDisposition) bool {
	return d != nil && (d.Operation == "" || d.Operation == disableCredential || d.Operation == deleteCredential || d.Operation == "restore_credential")
}

func prepareRuleDeletionStore(tx *bolt.Tx) error {
	meta := tx.Bucket([]byte("meta"))
	marker := meta.Get([]byte(ruleDeletionBucketsKey))
	b := tx.Bucket([]byte(ruleRevocationsBucket))
	if marker != nil {
		if string(marker) != "1" || b == nil {
			return fmt.Errorf("incomplete quality store: rule revocation receipts are missing or unsupported")
		}
		return b.ForEach(func(k, v []byte) error {
			_, decodeErr := hex.DecodeString(string(k))
			if len(k) != 64 || decodeErr != nil || len(v) != 1 || v[0] != 1 {
				return fmt.Errorf("incomplete quality store: invalid rule revocation receipt")
			}
			return nil
		})
	}
	if b != nil || meta.Get([]byte(ruleLifecycleMigrationKey)) != nil {
		return fmt.Errorf("incomplete quality store: rule revocation marker is missing")
	}
	if _, err := tx.CreateBucket([]byte(ruleRevocationsBucket)); err != nil {
		return err
	}
	return meta.Put([]byte(ruleDeletionBucketsKey), []byte("1"))
}

func completedRuleDeletion(cmd *ruleCommandRecord) bool {
	return cmd != nil && cmd.Kind == "delete" && cmd.State == "completed" && cmd.RuleID == "" &&
		cmd.AliasOf == "" && cmd.Deletion != nil && cmd.Deletion.Stage == "completed"
}

func (en *Engine) ruleRevokedLocked(id string) bool {
	return id != "" && en.ruleRevocations[fingerprint(id)]
}

// Revocation is durable before cancellation is signalled. Cleanup is local and
// can resume after restart without replaying model calls or credential writes.
func (en *Engine) acceptRuleDelete(ctx context.Context, key, id string, revision uint64) (*ruleCommandReceipt, error) {
	if id == "" || revision == 0 {
		return nil, fmt.Errorf("invalid_request: id and revision required")
	}
	hash := fingerprint(struct {
		Kind, ID string
		Revision uint64
	}{"delete", id, revision})
	if key == "" {
		key = "delete-" + hash
	}
	en.mu.Lock()
	available := en.mutableLocked()
	en.mu.Unlock()
	if available != nil {
		return nil, available
	}
	// Independent quality pauses are host-owned obligations, not ordinary
	// credential dispositions. The official host rejects their release.
	if en.Capabilities().QualityPause {
		actions, err := en.host.Actions(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range actions {
			if a.RuleID == id {
				return nil, fmt.Errorf("conflict: 此规则持有独立质量暂停，解除暂停后才能删除。")
			}
		}
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	prior, err := en.findRuleCommand(key, hash)
	if err != nil {
		if strings.HasPrefix(err.Error(), "unavailable:") {
			en.persistFailure(err)
		}
		return nil, err
	}
	if prior != nil {
		return en.ruleCommandViewLocked(prior), nil
	}
	if err := en.mutableLocked(); err != nil {
		return nil, err
	}
	r := en.rules[id]
	if r == nil {
		// A second window may arrive after cleanup. Match the original ID
		// and revision to a durable terminal command, never the rule name.
		originalKey := en.completedDeleteKeys[hash]
		if !en.ruleRevokedLocked(id) || originalKey == "" {
			return nil, fmt.Errorf("not_found: 此规则已不存在，请刷新规则列表。")
		}
		original, err := en.findRuleCommand(originalKey, hash)
		if err != nil || !completedRuleDeletion(original) {
			return nil, fmt.Errorf("unavailable: completed deletion receipt cannot be verified")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		receipt := consumedRuleCommand(*original)
		receipt.Key = key
		if err := en.store.Write(func(tx *bolt.Tx) error { return putRuleCommand(tx, &receipt) }); err != nil {
			return nil, err
		}
		return &receipt.ruleCommandReceipt, nil
	}
	if ruleDeleting(r) {
		original, err := en.findRuleCommand(r.DeletionCommandID, "")
		if err != nil || original == nil || original.Kind != "delete" || original.RuleID != id || original.AliasOf != "" ||
			(original.State != "accepted" && original.State != "running") {
			return nil, fmt.Errorf("unavailable: deletion receipt cannot be verified")
		}
		if original.Revision != revision || original.RequestHash != hash {
			return nil, fmt.Errorf("conflict: stale rule revision for deletion")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		now := en.now()
		alias := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: key, Kind: "delete", State: "accepted", RuleID: id, Revision: revision, CreatedAt: &now}, RequestHash: hash, AliasOf: original.Key}
		c := changes()
		c.ruleCommand = alias
		if err := en.commitLocked(c); err != nil {
			return nil, err
		}
		return en.ruleCommandViewLocked(alias), nil
	}
	if r.Revision != revision {
		return nil, fmt.Errorf("conflict: 规则已更新，请刷新后再删除。")
	}
	if r.ActionID != "" || r.BlockedAuthID != "" {
		if !en.Capabilities().QualityPause {
			return nil, unsupportedQuality()
		}
		return nil, fmt.Errorf("conflict: 此规则的独立质量暂停尚待核对。")
	}
	for _, d := range en.managed {
		if dispositionOwnsRule(d, id) && !ordinaryRuleHandling(d) {
			return nil, fmt.Errorf("conflict: 此规则仍有独立暂停或未识别的处置归属，需要先核对。")
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	now := en.now()
	cmd := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: key, Kind: "delete", State: "accepted", RuleID: id, Revision: revision, CreatedAt: &now, Deletion: &ruleDeletionProgress{Stage: "revoked"}}, RequestHash: hash}
	next := cloneRule(r)
	next.Revision++
	next.DeletionCommandID, next.Enabled, next.SchedulingEnabled = key, false, false
	resetRule(next)
	next.Status = "deleting"
	c := changes()
	c.rules[id], c.ruleCommand, c.timers = next, cmd, en.changedTimer(id, false)
	en.cancelRuleChangesLocked(c, id, "rule_deleting")
	if err := en.commitLocked(c); err != nil {
		return nil, err
	}
	delete(en.scheduleRetry, id)
	if cancel := en.scanCancels[id]; cancel != nil {
		cancel()
	}
	en.compactQueueLocked()
	if !en.deletionWorkerRunning {
		en.deletionWorkerRunning = true
		en.wg.Add(1)
		go en.ruleDeletionWorker()
	}
	return en.ruleCommandViewLocked(cmd), nil
}

// The Go compatibility method waits for the same background command. HTTP
// callers receive the durable receipt immediately through acceptRuleDelete.
func (en *Engine) DeleteRule(ctx context.Context, id string, revision uint64) error {
	cmd, err := en.acceptRuleDelete(ctx, "", id, revision)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		status, err := en.ruleCommandStatus(cmd.Key)
		if err != nil {
			return err
		}
		if status.State == "completed" {
			return nil
		}
		if status.State == "awaiting_verification" {
			return fmt.Errorf("unavailable: deletion requires store recovery")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-en.ctx.Done():
			return fmt.Errorf("unavailable: deletion will resume after service restart")
		case <-ticker.C:
		}
	}
}

func (en *Engine) deletionProgressLocked(id string) ruleDeletionProgress {
	p := ruleDeletionProgress{Stage: "cleaning"}
	if en.scanning[id] || en.commandAdmissions[id] != "" {
		p.WaitingReason = "waiting_for_scan"
	}
	for runID, r := range en.runs {
		if r.Config.RuleID == id && (en.active[runID] != nil || en.executing[runID]) {
			p.PendingRuns++
		}
	}
	if p.PendingRuns != 0 {
		p.WaitingReason = "waiting_for_runs"
	}
	for _, write := range en.credentialWrites {
		if dispositionOwnsRule(&write, id) {
			p.PendingWrites++
		}
	}
	if p.PendingWrites != 0 {
		p.WaitingReason = "waiting_for_external_write"
	}
	if p.WaitingReason != "" {
		p.Stage = "draining"
	}
	return p
}

func (en *Engine) ruleDeletionWorker() {
	defer en.wg.Done()
	timer := time.NewTicker(50 * time.Millisecond)
	defer timer.Stop()
	for {
		en.mu.Lock()
		pending := false
		if !en.closed && en.fault == nil {
			for _, id := range en.sortedRuleIDsLocked() {
				if !ruleDeleting(en.rules[id]) {
					continue
				}
				if err := en.advanceRuleDeletionLocked(id); err != nil {
					en.persistFailure(err)
					break
				}
				pending = pending || ruleDeleting(en.rules[id])
			}
		}
		if !pending || en.closed || en.fault != nil {
			en.deletionWorkerRunning = false
			en.mu.Unlock()
			return
		}
		en.mu.Unlock()
		select {
		case <-en.ctx.Done():
			en.mu.Lock()
			en.deletionWorkerRunning = false
			en.mu.Unlock()
			return
		case <-timer.C:
		}
	}
}

func (en *Engine) advanceRuleDeletionLocked(id string) error {
	r := en.rules[id]
	cmd, err := en.findRuleCommand(r.DeletionCommandID, "")
	if err != nil || cmd == nil || cmd.Kind != "delete" || cmd.RuleID != id {
		return fmt.Errorf("incomplete quality store: deletion command is missing or inconsistent")
	}
	progress := en.deletionProgressLocked(id)
	if progress.WaitingReason != "" {
		if cmd.State == "running" && cmd.Deletion != nil && *cmd.Deletion == progress {
			return nil
		}
		cmd.State, cmd.Deletion = "running", &progress
		return en.store.Write(func(tx *bolt.Tx) error { return putRuleCommand(tx, cmd) })
	}
	return en.cleanupRuleLocked(id, cmd)
}

func consumedRuleCommand(r ruleCommandRecord) ruleCommandRecord {
	state := "consumed"
	var deletion *ruleDeletionProgress
	if r.Kind == "delete" {
		state, deletion = "completed", &ruleDeletionProgress{Stage: "completed"}
	}
	return ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: r.Key, Kind: r.Kind, State: state, Deletion: deletion}, RequestHash: r.RequestHash}
}

// A shared disposition retains only surviving ownership. Removing an error
// source cannot grant new recovery rights or delete another rule's evidence.
func (en *Engine) detachRuleDisposition(d *CredentialDisposition, id string, drop map[string]bool) *CredentialDisposition {
	if !dispositionOwnsRule(d, id) {
		return d
	}
	next := cloneValue(d)
	// Older answer-only records infer ownership from RuleID. Once deletion
	// leaves no answer owner, that surviving origin must never gain recovery.
	if owner := answerOwner(d); owner == "" || owner == id {
		next.NoAnswerOwner = true
	}
	if next.AnswerOwnerRuleID == id {
		next.AnswerOwnerRuleID = ""
	}
	if next.ErrorSource != nil && next.ErrorSource.RuleID == id {
		next.ErrorSource = nil
		next.UpstreamCondition, next.CatalogMissingModel, next.TriggerRunID, next.TriggerAuthID = "", "", "", ""
	}
	if next.RuleID == id {
		next.RuleID, next.RuleRevision = "", 0
		if owner := next.AnswerOwnerRuleID; owner != "" && en.rules[owner] != nil {
			next.RuleID = owner
		} else if source := next.ErrorSource; source != nil && en.rules[source.RuleID] != nil {
			next.RuleID, next.RuleRevision = source.RuleID, source.RuleRevision
		}
		if next.RuleID == "" {
			return nil
		}
	}
	if drop[next.RunID] {
		next.RunID = ""
	}
	if drop[next.TriggerRunID] {
		next.TriggerRunID, next.TriggerAuthID = "", ""
	}
	if next.RuleID == "" && next.AnswerOwnerRuleID == "" && next.ErrorSource == nil {
		return nil
	}
	return next
}

func (en *Engine) cleanupRuleLocked(id string, command *ruleCommandRecord) error {
	drop := make(map[string]bool)
	batches := make(map[string]bool)
	if r := en.rules[id]; r != nil && r.LastScopeBatch != "" {
		batches[r.LastScopeBatch] = true
	}
	for runID, r := range en.runs {
		if r.Config.RuleID == id {
			drop[runID] = true
			if r.Config.ScopeBatchID != "" {
				batches[r.Config.ScopeBatchID] = true
			}
		}
	}
	updates := make(map[string]*CredentialDisposition)
	holds := make(map[string]*credentialLoginHold)
	for authID, hold := range en.loginHolds {
		if _, linked := hold.MissingEntryRules[id]; linked {
			next := *hold
			next.MissingEntryRules = maps.Clone(hold.MissingEntryRules)
			delete(next.MissingEntryRules, id)
			holds[authID] = &next
		}
	}
	deletedActions := make(map[string]bool)
	for authID, d := range en.managed {
		if dispositionOwnsRule(d, id) {
			updates[authID] = en.detachRuleDisposition(d, id, drop)
			if updates[authID] == nil && d.ActionID != "" {
				deletedActions[d.ActionID] = true
			}
		}
	}
	for authID, d := range en.managed {
		if next, changed := updates[authID]; changed {
			d = next
		}
		if d != nil {
			delete(deletedActions, d.ActionID)
		}
	}
	timers := make(map[string]bool, len(en.timers))
	for ruleID, active := range en.timers {
		if ruleID != id {
			timers[ruleID] = active
		}
	}
	err := en.store.Write(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte(ruleRevocationsBucket)).Put([]byte(fingerprint(id)), []byte{1}); err != nil {
			return err
		}
		if err := tx.Bucket([]byte("rules")).Delete([]byte(id)); err != nil {
			return err
		}
		if err := put(tx, "meta", ruleTimersKey, timers); err != nil {
			return err
		}
		for authID, hold := range holds {
			if err := put(tx, "meta", loginHoldPrefix+authID, hold); err != nil {
				return err
			}
		}
		for authID, d := range updates {
			if d == nil {
				if err := deleteQualityTaskRow(tx, "meta", dispositionPrefix+authID); err != nil {
					return err
				}
			} else if err := put(tx, "meta", dispositionPrefix+authID, d); err != nil {
				return err
			}
		}
		if err := deleteRuleRecords(tx, drop, id, nil, nil); err != nil {
			return err
		}
		var audits []string
		if err := tx.Bucket([]byte("audit")).ForEach(func(key, raw []byte) error {
			var a Audit
			if err := json.Unmarshal(raw, &a); err != nil {
				return err
			}
			if deletedActions[a.ActionID] {
				audits = append(audits, string(key))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range audits {
			if err := tx.Bucket([]byte("audit")).Delete([]byte(key)); err != nil {
				return err
			}
		}
		var receipts = make(map[string]runReceipt)
		if err := tx.Bucket([]byte("idempotency")).ForEach(func(key, raw []byte) error {
			var r runReceipt
			if err := json.Unmarshal(raw, &r); err != nil {
				return err
			}
			if drop[r.ID] {
				r.ID = ""
				receipts[string(key)] = r
			}
			return nil
		}); err != nil {
			return err
		}
		for key, r := range receipts {
			if err := put(tx, "idempotency", key, r); err != nil {
				return err
			}
		}
		return consumeRuleCommands(tx, id)
	})
	if err != nil {
		return err
	}
	if en.ruleRevocations == nil {
		en.ruleRevocations = make(map[string]bool)
	}
	en.ruleRevocations[fingerprint(id)] = true
	if command != nil {
		if en.completedDeleteKeys == nil {
			en.completedDeleteKeys = make(map[string]string)
		}
		en.completedDeleteKeys[command.RequestHash] = command.Key
	}
	delete(en.rules, id)
	delete(en.scheduleRetry, id)
	delete(en.finishedRules, id)
	delete(en.commandAdmissions, id)
	delete(en.scanCancels, id)
	delete(en.scanning, id)
	for batch := range batches {
		delete(en.scopeBatches, batch)
		delete(en.roundRemaining, batch)
	}
	for runID := range drop {
		delete(en.runs, runID)
	}
	for authID, d := range updates {
		if d == nil {
			delete(en.managed, authID)
		} else {
			en.managed[authID] = d
		}
	}
	en.timers = timers
	for authID, hold := range holds {
		en.loginGeneration++
		hold.generation = en.loginGeneration
		en.loginHolds[authID] = hold
	}
	en.summary = metricsProjection{}
	en.directory.revision.Add(1)
	en.compactQueueLocked()
	en.notifyWorkersLocked()
	return nil
}

func consumeRuleCommands(tx *bolt.Tx, id string) error {
	b := tx.Bucket([]byte(ruleCommandsBucket))
	if b == nil {
		return nil
	}
	var updates []ruleCommandRecord
	if err := b.ForEach(func(key, raw []byte) error {
		var cmd ruleCommandRecord
		if err := json.Unmarshal(raw, &cmd); err != nil {
			return err
		}
		if cmd.Key != string(key) {
			return fmt.Errorf("invalid rule command identity")
		}
		if cmd.RuleID == id {
			updates = append(updates, consumedRuleCommand(cmd))
		}
		return nil
	}); err != nil {
		return err
	}
	for i := range updates {
		if err := putRuleCommand(tx, &updates[i]); err != nil {
			return err
		}
	}
	return nil
}

// The migration only removes invalid local ownership. Host quality-pause
// intents remain independent records and protect their historical rules.
func (en *Engine) migrateRuleDeletion() error {
	en.ruleRevocations = make(map[string]bool)
	en.completedDeleteKeys = make(map[string]string)
	protected, orphaned := make(map[string]bool), make(map[string]bool)
	deletedEvidence := make(map[string]bool)
	previouslyMigrated := false
	err := en.store.db.View(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte(ruleRevocationsBucket)).ForEach(func(key, _ []byte) error {
			en.ruleRevocations[string(key)] = true
			return nil
		}); err != nil {
			return err
		}
		meta := tx.Bucket([]byte("meta"))
		version := meta.Get([]byte(ruleLifecycleMigrationKey))
		if version != nil && string(version) != "1" {
			return fmt.Errorf("unsupported rule lifecycle migration")
		}
		previouslyMigrated = version != nil
		if err := tx.Bucket([]byte("idempotency")).ForEach(func(_, raw []byte) error {
			var receipt runReceipt
			return json.Unmarshal(raw, &receipt)
		}); err != nil {
			return err
		}
		// Validate every authority the cleanup may touch before any migration
		// transaction. A damaged audit or receipt must not permit partial erasure.
		if err := tx.Bucket([]byte("audit")).ForEach(func(key, raw []byte) error {
			var a Audit
			if err := json.Unmarshal(raw, &a); err != nil {
				return err
			}
			if a.ID != string(key) {
				return fmt.Errorf("incomplete quality store: invalid audit identity")
			}
			if a.RuleID != "" && en.rules[a.RuleID] == nil {
				orphaned[a.RuleID] = true
			}
			if a.Kind == "rule_deleted" && a.RuleID != "" {
				deletedEvidence[a.RuleID] = true
			}
			return nil
		}); err != nil {
			return err
		}
		if err := meta.ForEach(func(key, raw []byte) error {
			if strings.HasPrefix(string(key), "intent:") {
				var intent Action
				if err := json.Unmarshal(raw, &intent); err != nil {
					return err
				}
				protected[intent.RuleID] = true
			}
			return nil
		}); err != nil {
			return err
		}
		if b := tx.Bucket([]byte(ruleCommandsBucket)); b != nil {
			if err := b.ForEach(func(key, raw []byte) error {
				var cmd ruleCommandRecord
				if err := json.Unmarshal(raw, &cmd); err != nil {
					return err
				}
				if cmd.Key != string(key) {
					return fmt.Errorf("incomplete quality store: invalid command identity")
				}
				if completedRuleDeletion(&cmd) {
					en.completedDeleteKeys[cmd.RequestHash] = cmd.Key
				}
				if cmd.AliasOf != "" {
					var primary ruleCommandRecord
					if err := json.Unmarshal(b.Get([]byte(cmd.AliasOf)), &primary); err != nil {
						return err
					}
					if err := validateRuleDeleteAlias(&cmd, &primary); err != nil {
						return err
					}
				}
				if cmd.Kind == "delete" && (cmd.State == "accepted" || cmd.State == "running") {
					rule := en.rules[cmd.RuleID]
					primaryKey := cmd.Key
					if cmd.AliasOf != "" {
						primaryKey = cmd.AliasOf
					}
					if !ruleDeleting(rule) || rule.DeletionCommandID != primaryKey || rule.Enabled || rule.SchedulingEnabled {
						return fmt.Errorf("incomplete quality store: delete receipt lacks revoked rule")
					}
				}
				if cmd.RuleID != "" && en.rules[cmd.RuleID] == nil {
					orphaned[cmd.RuleID] = true
				}
				return nil
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, r := range en.rules {
		if en.ruleRevokedLocked(r.ID) {
			return fmt.Errorf("incomplete quality store: revoked rule payload reappeared")
		}
		if ruleDeleting(r) {
			cmd, err := en.findRuleCommand(r.DeletionCommandID, "")
			if err != nil || cmd == nil || cmd.Kind != "delete" || cmd.RuleID != r.ID || cmd.State != "accepted" && cmd.State != "running" {
				return fmt.Errorf("incomplete quality store: revoked rule lacks delete receipt")
			}
		}
	}
	for _, run := range en.runs {
		if id := run.Config.RuleID; id != "" && en.rules[id] == nil {
			orphaned[id] = true
		}
	}
	for id := range en.timers {
		if en.rules[id] == nil {
			orphaned[id] = true
		}
	}
	for _, hold := range en.loginHolds {
		for id := range hold.MissingEntryRules {
			if en.rules[id] == nil {
				orphaned[id] = true
			}
		}
	}
	for _, d := range en.managed {
		if !ordinaryRuleHandling(d) {
			protected[d.RuleID], protected[d.AnswerOwnerRuleID] = true, true
			if d.ErrorSource != nil {
				protected[d.ErrorSource.RuleID] = true
			}
			continue
		}
		for _, id := range []string{d.RuleID, d.AnswerOwnerRuleID} {
			if id != "" && en.rules[id] == nil {
				orphaned[id] = true
			}
		}
		if d.ErrorSource != nil && d.ErrorSource.RuleID != "" && en.rules[d.ErrorSource.RuleID] == nil {
			orphaned[d.ErrorSource.RuleID] = true
		}
	}
	for id := range orphaned {
		if previouslyMigrated && !protected[id] && !en.ruleRevokedLocked(id) && !deletedEvidence[id] {
			return fmt.Errorf("incomplete quality store: missing rule without a deletion receipt")
		}
	}
	for id := range orphaned {
		if !protected[id] {
			if err := en.cleanupRuleLocked(id, nil); err != nil {
				return err
			}
		}
	}
	for _, id := range en.sortedRuleIDsLocked() {
		if ruleDeleting(en.rules[id]) {
			if err := en.advanceRuleDeletionLocked(id); err != nil {
				return err
			}
		}
	}
	var ownerless []string
	for id, d := range en.managed {
		if d.RuleID == "" && d.AnswerOwnerRuleID == "" && d.ErrorSource == nil && ordinaryRuleHandling(d) {
			ownerless = append(ownerless, id)
		}
	}
	if err := en.store.Write(func(tx *bolt.Tx) error {
		for _, id := range ownerless {
			if err := deleteQualityTaskRow(tx, "meta", dispositionPrefix+id); err != nil {
				return err
			}
		}
		return tx.Bucket([]byte("meta")).Put([]byte(ruleLifecycleMigrationKey), []byte("1"))
	}); err != nil {
		return err
	}
	for _, id := range ownerless {
		delete(en.managed, id)
	}
	return nil
}
