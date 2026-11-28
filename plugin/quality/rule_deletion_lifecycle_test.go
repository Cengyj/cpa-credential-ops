package quality

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

func awaitRuleDeletion(t *testing.T, en *Engine, key string) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		cmd, err := en.ruleCommandStatus(key)
		if err != nil {
			t.Fatal(err)
		}
		if cmd.State == "completed" {
			if cmd.RuleID != "" || cmd.Result != nil || cmd.Deletion == nil || cmd.Deletion.Stage != "completed" {
				t.Fatalf("non-minimal deletion receipt: %+v", cmd)
			}
			return
		}
		select {
		case <-deadline.C:
			t.Fatalf("deletion did not finish: %+v", cmd)
		case <-time.After(time.Millisecond):
		}
	}
}

type deletionDirectory struct {
	Host
	entered, release chan struct{}
}

func (h *deletionDirectory) Targets(context.Context) ([]Target, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-h.release
	return h.Host.Targets(context.Background())
}

func TestRuleDeletionDrainsUncancelableScanAndConsumesAllCommands(t *testing.T) {
	en, _, rule := scopeFixture(t, scopedTarget("one", "a", "b"))
	rule.IdempotencyKey = "deleted-create"
	create := ruleCreation(*rule, "")
	create.RuleID = rule.ID
	if err := en.store.Write(func(tx *bolt.Tx) error { return putRuleCommand(tx, create) }); err != nil {
		t.Fatal(err)
	}
	h := &deletionDirectory{Host: en.host, entered: make(chan struct{}, 1), release: make(chan struct{})}
	en.host = h
	if _, err := en.acceptRuleRun(t.Context(), "deleted-run", rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	<-h.entered
	cmd, err := en.acceptRuleDelete(t.Context(), "deleted-delete", rule.ID, rule.Revision)
	if err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	if !ruleDeleting(en.rules[rule.ID]) || en.rules[rule.ID].Enabled || en.rules[rule.ID].SchedulingEnabled {
		t.Fatal("execution intent not revoked")
	}
	en.mu.Unlock()
	if _, err := en.acceptRuleRun(t.Context(), "late-run", rule.ID, rule.Revision); err == nil {
		t.Fatal("old page admitted a run")
	}
	if _, err := en.acceptRuleDelete(t.Context(), cmd.Key, rule.ID, rule.Revision+1); err == nil {
		t.Fatal("changed delete parameters reused key")
	}
	if duplicate, err := en.acceptRuleDelete(t.Context(), cmd.Key, rule.ID, rule.Revision); err != nil || duplicate.Key != cmd.Key {
		t.Fatal(duplicate, err)
	}
	status, _ := en.ruleCommandStatus(cmd.Key)
	if status.State == "completed" {
		t.Fatal("reported deletion before scan returned")
	}
	if row, err := en.TaskProvider().Detail("rule_command:" + cmd.Key); err != nil || row.Kind != "rule_delete" || !row.Active {
		t.Fatal(row, err)
	}
	close(h.release)
	awaitRuleDeletion(t, en, cmd.Key)
	en.wg.Wait()
	for _, key := range []string{"deleted-create", "deleted-run"} {
		receipt, err := en.ruleCommandStatus(key)
		if err != nil || receipt.State != "consumed" || receipt.RuleID != "" || receipt.Result != nil {
			t.Fatal(receipt, err)
		}
	}
	if _, err := en.TaskProvider().Detail("rule_command:" + cmd.Key); !errors.Is(err, taskquery.ErrNotFound) {
		t.Fatal("completed deletion remained a business task", err)
	}
	en.mu.Lock()
	if len(en.scopeBatches) != 0 || len(en.scanning) != 0 || len(en.scanCancels) != 0 || len(en.commandAdmissions) != 0 || len(en.roundRemaining) != 0 || len(en.finishedRules) != 0 {
		t.Fatal("memory references survived")
	}
	en.mu.Unlock()
	if err := en.store.db.View(func(tx *bolt.Tx) error {
		for _, bucket := range []string{"runs", pendingRuleCommandsBucket, taskquery.IndexBucket} {
			b := tx.Bucket([]byte(bucket))
			if b != nil && b.Stats().KeyN != 0 {
				t.Fatalf("residual %s records", bucket)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type deletionExecution struct {
	Host
	entered, release chan struct{}
}

func (h *deletionExecution) Execute(context.Context, Execution) Sample {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-h.release
	return Sample{ExecutionStatus: "completed", QualityVerdict: "incorrect", Output: "late answer"}
}

func TestRuleDeletionCancelsQueuedAndDrainsActualWorker(t *testing.T) {
	en, _, rule := scopeFixture(t, scopedTarget("one", "a", "b"), scopedTarget("two", "a", "b"))
	h := &deletionExecution{Host: en.host, entered: make(chan struct{}, 1), release: make(chan struct{})}
	en.host = h
	if _, err := en.dispatchRule(t.Context(), rule.ID, rule.Revision, false); err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	task := en.nextRunnableLocked()
	en.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); en.executeTask(task) }()
	<-h.entered
	cmd, err := en.acceptRuleDelete(t.Context(), "delete-worker", rule.ID, rule.Revision)
	if err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	if p := en.deletionProgressLocked(rule.ID); p.PendingRuns != 1 || p.WaitingReason != "waiting_for_runs" {
		t.Fatal(p)
	}
	for id, run := range en.runs {
		if id != task.id && (run.CompletedAt == nil || !run.CancelRequested) {
			t.Fatal("queued child not cancelled")
		}
	}
	en.mu.Unlock()
	close(h.release)
	<-done
	awaitRuleDeletion(t, en, cmd.Key)
	en.wg.Wait()
	en.mu.Lock()
	defer en.mu.Unlock()
	if len(en.active) != 0 || len(en.busyAuth) != 0 || len(en.runs) != 0 || len(en.queue) != 0 {
		t.Fatal("work escaped cleanup")
	}
	late := changes()
	late.runs["late"] = &Run{ID: "late", Config: Frozen{RuleID: rule.ID}}
	if err := en.commitLocked(late); err == nil {
		t.Fatal("late callback resurrected deleted run")
	}
}

type deletionWriteHost struct {
	Host
	managedHost
	entered, release chan struct{}
}

func (h *deletionWriteHost) Capabilities() HostCapabilities {
	return h.Host.(interface{ Capabilities() HostCapabilities }).Capabilities()
}
func (h *deletionWriteHost) SetCredentialDisabled(ctx context.Context, s CredentialSnapshot, disabled bool) (CredentialSnapshot, error) {
	select {
	case h.entered <- struct{}{}:
	default:
	}
	<-h.release
	return h.managedHost.SetCredentialDisabled(ctx, s, disabled)
}

func TestRuleDeletionWaitsForIssuedExternalWriteWithoutReplay(t *testing.T) {
	f := managementTestFixture(t)
	en := f.engine
	rule := f.rule(t, disableCredential, true, false)
	f.answers["a"] = "5"
	h := &deletionWriteHost{Host: f.host, managedHost: f.host, entered: make(chan struct{}, 1), release: make(chan struct{})}
	en.host = h
	if _, err := en.dispatchRule(t.Context(), rule.ID, rule.Revision, false); err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	task := en.nextRunnableLocked()
	en.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); en.executeTask(task) }()
	select {
	case <-h.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("write not issued")
	}
	cmd, err := en.acceptRuleDelete(t.Context(), "delete-write", rule.ID, rule.Revision)
	if err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	if p := en.deletionProgressLocked(rule.ID); p.PendingWrites != 1 || p.WaitingReason != "waiting_for_external_write" {
		t.Fatal(p)
	}
	en.mu.Unlock()
	close(h.release)
	<-done
	awaitRuleDeletion(t, en, cmd.Key)
	en.wg.Wait()
	if len(f.patches) != 1 || f.deletes != 0 || !f.entries["one"].Disabled || len(en.managed) != 0 || len(en.runs) != 0 {
		t.Fatal("cleanup changed or replayed external result")
	}
}

func TestRuleDeletionRestartMigrationErasesOrphansAndPreservesManualHistory(t *testing.T) {
	en, _, rule := scopeFixture(t)
	now := en.now()
	c := changes()
	c.runs["orphan-run"] = &Run{ID: "orphan-run", Source: "scheduled_probe", Status: "completed", CompletedAt: &now, Config: Frozen{RuleID: "deleted-before-upgrade"}, Samples: []Sample{{Output: "private answer"}}}
	c.runs["manual"] = &Run{ID: "manual", Source: "manual_test", Status: "completed", CompletedAt: &now}
	c.dispositions = []*CredentialDisposition{{AuthID: "orphan", RuleID: "deleted-before-upgrade", State: "attention", Operation: disableCredential, ActionID: "orphan-action"}, {AuthID: "ownerless", State: "restored"}, {AuthID: "kept", RuleID: rule.ID, State: "disabled"}}
	c.audits = []Audit{en.audit("old-error", "deleted-before-upgrade", "orphan-run", "orphan-action", "private error")}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	old := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "orphan-create", Kind: "create", RuleID: "deleted-before-upgrade", State: "completed"}, RequestHash: "private-hash"}
	if err := en.store.Write(func(tx *bolt.Tx) error { return putRuleCommand(tx, old) }); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
		if err := en.load(); err != nil {
			t.Fatal(err)
		}
		if len(en.runs) != 1 || en.runs["manual"] == nil || len(en.managed) != 1 || en.managed["kept"] == nil || en.rules[rule.ID] == nil {
			t.Fatal("migration was incomplete or overbroad")
		}
	}
	if err := en.store.db.View(func(tx *bolt.Tx) error {
		for _, bucket := range []string{"runs", "audit", "meta", ruleCommandsBucket, taskquery.IndexBucket} {
			returnErr := tx.Bucket([]byte(bucket)).ForEach(func(_, raw []byte) error {
				if strings.Contains(string(raw), "deleted-before-upgrade") || strings.Contains(string(raw), "private answer") || strings.Contains(string(raw), "orphan-action") {
					t.Fatal("migration retained deleted business payload", bucket)
				}
				return nil
			})
			if returnErr != nil {
				return returnErr
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleDeletionRestartResumesLocalCleanupAndRejectsMissingReceipt(t *testing.T) {
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "resume", true: "damaged"}[missing], func(t *testing.T) {
			en, _, rule := scopeFixture(t)
			next := cloneRule(rule)
			next.DeletionCommandID = "restart-delete"
			next.Enabled, next.SchedulingEnabled = false, false
			next.Status = "deleting"
			next.Revision++
			cmd := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "restart-delete", Kind: "delete", State: "running", RuleID: rule.ID, Revision: rule.Revision}, RequestHash: "known"}
			if err := en.store.Write(func(tx *bolt.Tx) error {
				if err := put(tx, "rules", rule.ID, next); err != nil {
					return err
				}
				if !missing {
					return putRuleCommand(tx, cmd)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
			err := en.load()
			if missing {
				if err == nil {
					t.Fatal("damaged store silently completed deletion")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			awaitRuleDeletion(t, en, cmd.Key)
			if en.rules[rule.ID] != nil {
				t.Fatal("restart retained deleting rule")
			}
		})
	}
}

func TestRuleDeletionTombstoneContainsNoRuleOrTaskPayload(t *testing.T) {
	en, _, rule := scopeFixture(t)
	cmd, err := en.acceptRuleDelete(t.Context(), "payload-delete", rule.ID, rule.Revision)
	if err != nil {
		t.Fatal(err)
	}
	awaitRuleDeletion(t, en, cmd.Key)
	en.wg.Wait()
	if err := en.store.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket([]byte(ruleCommandsBucket)).Get([]byte(cmd.Key))
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			return err
		}
		for key := range value {
			switch key {
			case "idempotency_key", "kind", "state", "request_hash", "deletion":
			default:
				t.Fatal("unexpected tombstone field", key)
			}
		}
		if strings.Contains(string(raw), rule.ID) {
			t.Fatal("rule mapping retained")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestRuleLifecycleMigrationFindsAuditAndTimerOnlyOrphansButKeepsIndependentPause(t *testing.T) {
	en, _, rule := scopeFixture(t)
	c := changes()
	c.audits = []Audit{en.audit("old-delete", "audit-only", "", "", "old business log")}
	c.timers = map[string]bool{"timer-only": true, rule.ID: true}
	c.loginHold = &credentialLoginHold{CredentialLoginPrepareRequest: CredentialLoginPrepareRequest{AuthID: "login-held", PreparationID: "preserved-login"}, State: "unknown", MissingEntryRules: map[string]uint64{"login-edge-only": 1, rule.ID: rule.Revision}}
	c.dispositions = []*CredentialDisposition{{AuthID: "ordinary", RuleID: "ordinary-orphan", State: "restored"}, {AuthID: "paused", RuleID: "independent-owner", Operation: "pause_credential", State: "disabled", ActionID: "independent-action"}}
	c.runs["paused-evidence"] = &Run{ID: "paused-evidence", Source: "scheduled_probe", Status: "completed", Config: Frozen{RuleID: "independent-owner"}}
	c.intent = &Action{RuleID: "independent-owner", ActionID: "independent-action", AuthID: "paused"}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
	if err := en.load(); err != nil {
		t.Fatal(err)
	}
	if en.timers["timer-only"] || !en.timers[rule.ID] || en.managed["ordinary"] != nil || en.managed["paused"] == nil || en.runs["paused-evidence"] == nil {
		t.Fatal("migration confused ordinary history with independent pause")
	}
	for _, id := range []string{"audit-only", "timer-only", "ordinary-orphan", "login-edge-only"} {
		if !en.ruleRevokedLocked(id) {
			t.Fatal("orphan was not revoked", id)
		}
	}
	if hold := en.loginHolds["login-held"]; hold == nil || len(hold.MissingEntryRules) != 1 || hold.MissingEntryRules[rule.ID] != rule.Revision {
		t.Fatal("cleanup damaged an independent account hold")
	}
	if en.ruleRevokedLocked("independent-owner") {
		t.Fatal("independent pause ownership silently discarded")
	}
	rows, err := en.History()
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.RuleID == "audit-only" {
			t.Fatal("audit-only orphan survived migration")
		}
	}
}

func TestRuleLifecycleMigrationValidatesAllHistoryBeforeErasure(t *testing.T) {
	en, _, _ := scopeFixture(t)
	run := &Run{ID: "orphan-evidence", Source: "scheduled_probe", Config: Frozen{RuleID: "missing-owner"}, Status: "completed"}
	if err := en.store.Put("runs", run.ID, run); err != nil {
		t.Fatal(err)
	}
	if err := en.store.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("audit")).Put([]byte("damaged"), []byte("invalid json"))
	}); err != nil {
		t.Fatal(err)
	}
	en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
	if err := en.load(); err == nil {
		t.Fatal("damaged history was treated as an empty store")
	}
	if err := en.store.Get("runs", run.ID, &Run{}); err != nil {
		t.Fatal("migration erased evidence before validating authority", err)
	}
}

func TestRuleRevocationStoreIntegrityFailsClosed(t *testing.T) {
	for _, scenario := range []string{"missing_bucket", "missing_marker", "invalid_marker", "invalid_revocation"} {
		t.Run(scenario, func(t *testing.T) {
			dir := t.TempDir()
			s, err := OpenStore(dir, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := bolt.Open(filepath.Join(dir, "quality.db"), 0600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Update(func(tx *bolt.Tx) error {
				switch scenario {
				case "missing_bucket":
					return tx.DeleteBucket([]byte(ruleRevocationsBucket))
				case "missing_marker":
					return tx.Bucket([]byte("meta")).Delete([]byte(ruleDeletionBucketsKey))
				case "invalid_marker":
					return tx.Bucket([]byte("meta")).Put([]byte(ruleDeletionBucketsKey), []byte("2"))
				default:
					return tx.Bucket([]byte(ruleRevocationsBucket)).Put([]byte("invalid"), []byte{1})
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := OpenStore(dir, 0); err == nil {
				_ = reopened.Close()
				t.Fatal("damaged revocation store was reinitialized")
			}
		})
	}
}

func TestDeletingSharedErrorSourcePreservesOnlyOtherRuleOwnership(t *testing.T) {
	en, _, owner := scopeFixture(t)
	other, err := en.SaveRule(t.Context(), Rule{Name: "other", TargetScope: scopeAll, RunConfig: RunConfig{Models: []string{"a"}, QuestionID: "logic-boxes"}, Enabled: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	c := changes()
	c.disposition = &CredentialDisposition{AuthID: "shared", RuleID: owner.ID, AnswerOwnerRuleID: owner.ID, State: "disabled", Operation: disableCredential, ActionID: "shared-action", ErrorSource: &CredentialErrorSource{RuleID: other.ID, RuleRevision: other.Revision, RunID: "other-evidence", Condition: "unauthorized"}, UpstreamCondition: "unauthorized"}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	if err := en.DeleteRule(t.Context(), other.ID, other.Revision); err != nil {
		t.Fatal(err)
	}
	d := en.managed["shared"]
	if d == nil || d.RuleID != owner.ID || d.AnswerOwnerRuleID != owner.ID || d.ErrorSource != nil || d.UpstreamCondition != "" {
		t.Fatal("deletion damaged surviving answer ownership or retained source", d)
	}
	if err := en.DeleteRule(t.Context(), owner.ID, owner.Revision); err != nil {
		t.Fatal(err)
	}
	if en.managed["shared"] != nil {
		t.Fatal("last ordinary ownership survived")
	}
}
