package quality

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestManualDispositionAcknowledgmentRequiresQuiescentUncertainOwner(t *testing.T) {
	for _, tc := range []struct{ state, conflict string }{
		{"disabled", ""}, {"deleted", ""}, {"disable_pending", ""}, {"restore_pending", ""}, {"delete_pending", ""},
		{"attention", "deleting"}, {"attention", "writing"}, {"attention", "independent"}, {"disabled", "independent"}, {"attention", ""},
	} {
		t.Run(tc.state+"/"+tc.conflict, func(t *testing.T) {
			f := managementTestFixture(t)
			rule := f.rule(t, disableCredential, false, true)
			s, err := f.host.CredentialSnapshot(t.Context(), "one", "one")
			if err != nil {
				t.Fatal(err)
			}
			d := &CredentialDisposition{AuthID: s.AuthID, RuleID: rule.ID, RuleRevision: rule.Revision, State: tc.state, Operation: disableCredential, ActionID: ID(), Snapshot: s}
			if tc.conflict == "independent" {
				d.Operation = "pause_credential"
			}
			change := changes()
			change.disposition = d
			if err := f.engine.commitLocked(change); err != nil {
				t.Fatal(err)
			}
			if tc.conflict == "deleting" {
				f.engine.rules[rule.ID].DeletionCommandID = "delete-in-flight"
			}
			if tc.conflict == "writing" {
				f.engine.credentialWrites = map[string]CredentialDisposition{d.ActionID: *d}
			}
			eligible := tc.state == "attention" && tc.conflict == ""
			read := f.engine.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodGet, Path: "/v0/management/plugins/credential-ops/rules"})
			var listing struct {
				Items []struct {
					Handling []HandlingSummary `json:"handling"`
				} `json:"items"`
			}
			if read.StatusCode != http.StatusOK || json.Unmarshal(read.Body, &listing) != nil || len(listing.Items) != 1 ||
				len(listing.Items[0].Handling) != 1 || listing.Items[0].Handling[0].CanAcknowledge != eligible ||
				listing.Items[0].Handling[0].Operation != d.Operation || tc.conflict == "independent" && listing.Items[0].Handling[0].AnswerOwnerRuleID != "" {
				t.Fatalf("public handling eligibility differs from the action contract: %s", read.Body)
			}
			req := pluginapi.ManagementRequest{Method: http.MethodPost, Path: "/v0/management/plugins/credential-ops/rules/handling/acknowledge"}
			req.Body, _ = json.Marshal(map[string]string{"rule_id": rule.ID, "auth_id": "one", "action_id": d.ActionID})
			reply := f.engine.Handle(t.Context(), req)
			if (reply.StatusCode == http.StatusOK) != eligible || (f.engine.managed["one"].State == "acknowledged") != eligible {
				t.Fatalf("ack status=%d state=%s expected resolved=%v", reply.StatusCode, f.engine.managed["one"].State, eligible)
			}
			if len(f.patches)+f.deletes+f.probes != 0 {
				t.Fatal("acknowledgment changed CPA")
			}
		})
	}
}

type firstAcknowledgmentRead struct {
	*NativeHost
	entered, release chan struct{}
	blocked          atomic.Bool
}

func (h *firstAcknowledgmentRead) CredentialSnapshot(ctx context.Context, id, index string) (CredentialSnapshot, error) {
	if h.blocked.CompareAndSwap(false, true) {
		close(h.entered)
		select {
		case <-ctx.Done():
			return CredentialSnapshot{}, ctx.Err()
		case <-h.release:
		}
	}
	return h.NativeHost.CredentialSnapshot(ctx, id, index)
}

func TestLateAcknowledgmentCannotConsumeAnotherWindowsResolution(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, false, false)
	f.answers["a"], f.statusFailure = "5", true
	if _, err := f.round(t, rule); err != nil {
		t.Fatal(err)
	}
	d := f.engine.managed["one"]
	if d.State != "attention" {
		t.Fatal("uncertain action required")
	}
	f.verifyManagement(t)
	entry := f.entries["one"]
	entry.Disabled, entry.Status = false, "active"
	f.entries["one"] = entry
	h := &firstAcknowledgmentRead{NativeHost: f.host, entered: make(chan struct{}), release: make(chan struct{})}
	f.engine.host = h
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- f.engine.acknowledgeHandling(ctx, rule.ID, "one", d.ActionID) }()
	select {
	case <-h.entered:
	case <-ctx.Done():
		t.Fatal("first window did not reach the controlled read")
	}
	secondErr := f.engine.acknowledgeHandling(ctx, rule.ID, "one", d.ActionID)
	close(h.release)
	if firstErr := <-first; secondErr != nil || firstErr == nil || f.engine.managed["one"].State != "acknowledged" {
		t.Fatal("late resolution overwrote another window or blocked it", firstErr, secondErr)
	}
	history, err := f.engine.History()
	count := 0
	for _, event := range history {
		if event.Kind == "credential_handling_acknowledged" && event.ActionID == d.ActionID {
			count++
		}
	}
	if err != nil || count != 1 || len(f.patches) != 1 || f.deletes != 0 {
		t.Fatal("duplicate acknowledgment audit or external write", count, err)
	}
}

func TestAcknowledgeOnlyExpiresEvidenceDependingOnResolvedCredential(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, true, true)
	f.answers["a"], f.statusFailure = "5", true
	original, err := f.round(t, rule)
	if err != nil || len(original) != 1 || f.engine.managed["one"].State != "attention" {
		t.Fatal("uncertain action", err)
	}
	f.statusFailure = false
	f.verifyManagement(t)
	f.add("two")
	dispatch, err := f.engine.dispatchRule(t.Context(), rule.ID, rule.Revision, false)
	if err != nil || dispatch.Count != 1 {
		t.Fatal(dispatch, err)
	}
	var queued string
	for id, row := range f.engine.runs {
		if row.Config.AuthID == "two" && row.Status == "queued" {
			queued = id
		}
	}
	if queued == "" {
		t.Fatal("sibling did not queue")
	}
	entry := f.entries["one"]
	entry.Status, entry.Disabled = "active", false
	f.entries["one"] = entry
	if err := f.engine.acknowledgeHandling(t.Context(), rule.ID, "one", f.engine.managed["one"].ActionID); err != nil {
		t.Fatal(err)
	}
	if row := f.engine.runs[queued]; row.Status != "queued" || row.CancelRequested || row.HandlingEvidenceExpired {
		t.Fatalf("unrelated child became %s, cancelled=%v", row.Status, row.CancelRequested)
	}
	if !f.engine.runs[original[0].ID].HandlingEvidenceExpired {
		t.Fatal("old evidence kept mutation authority after acknowledged enablement")
	}
}

func TestRestartDoesNotPromoteIgnoredDeleteOnAlreadyDisabledCredential(t *testing.T) {
	f := managementTestFixture(t)
	r := f.rule(t, disableCredential, true, true)
	r.UpstreamErrorActions = map[string]string{"unauthorized": deleteCredential}
	r, err := f.engine.SaveRule(context.Background(), *r, true)
	if err != nil {
		t.Fatal(err)
	}
	f.answers["a"] = "5"
	runs, err := f.round(t, r)
	if err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_suspended" {
		t.Fatal("initial answer handling", runs, err)
	}
	f.upstreamStatus = 401
	recheck, err := f.round(t, r)
	if err != nil || len(recheck) != 1 || recheck[0].ActionStatus != "credential_kept_disabled" || f.deletes != 0 {
		t.Fatal("recheck", recheck, err)
	}
	d := f.engine.managed["one"]
	if errorPolicyCause(d) != "" || answerOwner(d) != r.ID {
		t.Fatal("incorrect initial recovery authority")
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	en, err := New(f.engine.cfg, f.host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.Close() })
	f.engine = en
	current := en.managed["one"]
	if !canRecoverDisabled(r, current) || current.ErrorSource != nil || current.ActionID != d.ActionID || len(f.patches) != 1 || f.deletes != 0 {
		t.Fatalf("restart changed handling: state=%s upstream=%q owner=%q writes=%d", current.State, current.UpstreamCondition, answerOwner(current), len(f.patches))
	}
}

func TestConfirmedMissingEntryExpiresEvidenceBeforeIdenticalFileReturns(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, false, false)
	originalFile := f.entries["one"]
	f.answers["a"] = "5"
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_suspended" {
		t.Fatal("initial suspension", err)
	}
	delete(f.entries, "one")
	if _, err := f.engine.visibleTargets(t.Context()); err != nil || f.engine.managed["one"].State != "entry_missing" {
		t.Fatal("missing entry was not verified", err)
	}
	f.entries["one"] = originalFile
	f.engine.mu.Lock()
	f.engine.decideLocked(runs[0])
	f.engine.mu.Unlock()
	if len(f.patches) != 1 || f.entries["one"].Disabled || !f.engine.runs[runs[0].ID].HandlingEvidenceExpired {
		t.Fatalf("late result changed the recreated file: writes=%d expired=%v", len(f.patches), f.engine.runs[runs[0].ID].HandlingEvidenceExpired)
	}
}

func TestGroupObservationRejectsExtraMemberAndNewerAbsentOwner(t *testing.T) {
	for _, scenario := range []string{"extra-disabled-member", "absent-owner-replaced"} {
		t.Run(scenario, func(t *testing.T) {
			en, host, rule := retainedProviderGroup(t)
			ctx := en.inventoryContextLocked(t.Context())
			for id, s := range host.snapshots {
				s.Disabled = false
				host.snapshots[id] = s
			}
			switch scenario {
			case "extra-disabled-member":
				member := host.snapshots["a"]
				member.AuthID, member.AuthIndex, member.Disabled = "c", "ix-c", true
				member.ProviderMembers = []string{"a", "b", "c"}
				host.snapshots["c"] = member
			case "absent-owner-replaced":
				current := host.snapshots["a"]
				host.snapshots = map[string]CredentialSnapshot{}
				for _, id := range []string{"c", "d"} {
					current.AuthID, current.AuthIndex, current.ProviderMembers = id, "ix-"+id, []string{"c", "d"}
					host.snapshots[id] = current
				}
				newer := *en.managed["b"]
				newer.ActionID, newer.State = "newer-owner", "attention"
				update := changes()
				update.disposition = &newer
				if err := en.commitLocked(update); err != nil {
					t.Fatal(err)
				}
			}
			targets, err := host.Targets(ctx)
			if err != nil {
				t.Fatal(err)
			}
			err = en.observeEnabledProviderGroupLocked(ctx, targets, en.managed["a"], host.CredentialSnapshot)
			if err == nil || !activeDisposition(en.managed["a"]) || !activeDisposition(en.managed["b"]) || len(host.writes) != 0 || en.rules[rule.ID] == nil {
				t.Fatalf("partial or outdated group observation retired ownership: err=%v states=%s/%s", err, en.managed["a"].State, en.managed["b"].State)
			}
		})
	}
}

// An imported receipt may name its originating rule and explicit answer owner
// independently. Only the owner's complete original model plan can restore it.
func TestExplicitAnswerOwnerCannotRestoreWithShorterModelPlan(t *testing.T) {
	f := managementTestFixture(t)
	origin := f.rule(t, disableCredential, true, true)
	owner := f.rule(t, disableCredential, true, true)
	owner.TargetScope = scopeAllCredentials
	owner.Models = []string{"a"}
	owner, err := f.engine.SaveRule(t.Context(), *owner, true)
	if err != nil {
		t.Fatal(err)
	}
	f.answers["a"] = "5"
	if _, err := f.round(t, origin); err != nil {
		t.Fatal(err)
	}
	current := *f.engine.managed["one"]
	current.AnswerOwnerRuleID = owner.ID
	update := changes()
	update.disposition = &current
	if err := f.engine.commitLocked(update); err != nil {
		t.Fatal(err)
	}
	f.answers["a"], f.answers["b"] = "4", "5"
	before := f.probes
	receipt, err := f.engine.dispatchRule(t.Context(), owner.ID, owner.Revision, false)
	if err != nil {
		t.Fatal(err)
	}
	if task := f.engine.nextRunnableLocked(); task != nil {
		f.engine.executeTask(task)
	}
	if receipt.Count != 0 || len(receipt.SkipDetails) != 1 || receipt.SkipDetails[0].Code != "recovery_models_changed" || !f.entries["one"].Disabled || f.probes != before || len(f.patches) != 1 {
		t.Fatalf("explicit owner used a shorter plan: admitted=%d probes=%d writes=%d", receipt.Count, f.probes-before, len(f.patches))
	}
}

func TestHandlingSummaryProjectsWholeGroupAcknowledgmentPermission(t *testing.T) {
	en, _, _ := retainedProviderGroup(t)
	for _, d := range en.managed {
		d.State = "attention"
	}
	for _, busy := range []bool{false, true} {
		if busy {
			en.busyAuth["b"] = struct{}{}
		}
		for _, d := range en.managed {
			visible := en.handlingSummaryLocked(d)
			if visible.CanAcknowledge == busy || visible.AcknowledgeGroupSize != 2 || visible.Operation != disableCredential {
				t.Fatalf("incorrect permission for group member: %+v", visible)
			}
		}
	}
}

func TestUnlinkedPersistedErrorWaitsForConfirmedCPAEnablement(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, true, true)
	f.answers["a"] = "5"
	if _, err := f.round(t, rule); err != nil {
		t.Fatal(err)
	}
	legacy := *f.engine.managed["one"]
	legacy.UpstreamCondition = "unauthorized"
	change := changes()
	change.disposition = &legacy
	if err := f.engine.commitLocked(change); err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Close(); err != nil {
		t.Fatal(err)
	}
	en, err := New(f.engine.cfg, f.host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = en.Close() })
	before := en.managed["one"]
	if errorPolicyCause(before) == "" || before.AnswerOwnerRuleID != rule.ID || before.ErrorSource != nil || len(f.patches) != 1 {
		t.Fatal("restart discarded or invented unlinked historical provenance")
	}
	entry := f.entries["one"]
	entry.Status, entry.Disabled = "active", false
	f.entries["one"] = entry
	if _, err := en.visibleTargets(t.Context()); err != nil || activeDisposition(en.managed["one"]) ||
		en.managed["one"].ActionID != legacy.ActionID || len(f.patches) != 1 {
		t.Fatal("current CPA enablement did not retire the old barrier locally", err)
	}
}
