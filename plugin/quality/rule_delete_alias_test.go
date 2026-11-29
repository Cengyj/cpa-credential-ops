package quality

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

func TestConcurrentRuleDeleteKeysRecoverLostReplyAcrossRestart(t *testing.T) {
	en, base, rule := scopeFixture(t, scopedTarget("one", "a", "b"))
	h := &deletionDirectory{Host: en.host, entered: make(chan struct{}, 1), release: make(chan struct{})}
	en.host = h
	if _, err := en.acceptRuleRun(t.Context(), "alias-scan", rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	<-h.entered
	if _, err := en.acceptRuleDelete(t.Context(), "delete-a", rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	// The second browser loses this response and retains only its submitted key.
	if _, err := en.acceptRuleDelete(t.Context(), "delete-b", rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	recovered, err := en.ruleCommandStatus("delete-b")
	if err != nil || recovered.Key != "delete-b" || recovered.Kind != "delete" || recovered.Deletion == nil || recovered.State == "completed" {
		t.Fatal(recovered, err)
	}
	if _, err := en.acceptRuleDelete(t.Context(), "delete-b", rule.ID, rule.Revision+1); err == nil {
		t.Fatal("alias key accepted different parameters")
	}
	if _, err := en.acceptRuleDelete(t.Context(), "delete-c", rule.ID, rule.Revision+1); err == nil {
		t.Fatal("new alias accepted a different revision")
	}
	if _, err := en.ruleCommandStatus("delete-c"); err == nil {
		t.Fatal("rejected alias was persisted")
	}
	count := 0
	if err := en.TaskProvider().Scan(func(row taskquery.Summary) error {
		if row.Kind == "rule_delete" {
			count++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("aliases created %d deletion tasks", count)
	}
	detail, err := en.TaskProvider().Detail("rule_command:delete-b")
	if err != nil || detail.Ref != "rule_command:delete-b" || detail.ID != "delete-b" || detail.Kind != "rule_delete" || !strings.Contains(detail.DetailPath, "delete-b") {
		t.Fatal(detail, err)
	}
	// Stop the original service before the blocked scan returns, leaving only
	// durable accepted deletion receipts for the next startup to finish.
	en.mu.Lock()
	en.closed = true
	en.mu.Unlock()
	close(h.release)
	en.wg.Wait()
	en.closed = false
	en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
	if err := en.load(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"delete-a", "delete-b"} {
		awaitRuleDeletion(t, en, key)
		replayed, err := en.acceptRuleDelete(t.Context(), key, rule.ID, rule.Revision)
		if err != nil || replayed.Key != key || replayed.State != "completed" || replayed.RuleID != "" {
			t.Fatal(replayed, err)
		}
		if err := en.store.db.View(func(tx *bolt.Tx) error {
			raw := tx.Bucket([]byte(ruleCommandsBucket)).Get([]byte(key))
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				return err
			}
			for name := range fields {
				switch name {
				case "idempotency_key", "kind", "state", "request_hash", "deletion":
				default:
					t.Fatal("alias retained business association", name)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	if base.executeCalls != 0 || en.rules[rule.ID] != nil {
		t.Fatal("recovery replayed the rule")
	}
	count = 0
	if err := en.TaskProvider().Scan(func(row taskquery.Summary) error {
		if row.Kind == "rule_delete" {
			count++
		}
		return nil
	}); err != nil || count != 0 {
		t.Fatal("completed aliases remained business tasks", count, err)
	}
}

func TestSecondDeleteArrivingAfterCleanupRequiresExactOriginalRevision(t *testing.T) {
	en, base, rule := scopeFixture(t, scopedTarget("one", "a", "b"))
	if _, err := en.acceptRuleDelete(t.Context(), "first-window", rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	awaitRuleDeletion(t, en, "first-window")
	for i, key := range []string{"late", "late-after-restart"} {
		if i > 0 {
			en.mu.Lock()
			err := en.load()
			en.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		}
		if _, err := en.acceptRuleDelete(t.Context(), key, rule.ID, rule.Revision); err != nil {
			t.Fatal(err)
		}
		awaitRuleDeletion(t, en, key)
		if _, err := en.acceptRuleDelete(t.Context(), key, rule.ID, rule.Revision+1); err == nil {
			t.Fatal("accepted altered retry")
		}
	}
	for _, invalid := range []struct {
		id       string
		revision uint64
	}{{rule.ID, rule.Revision + 1}, {"unknown", rule.Revision}} {
		if _, err := en.acceptRuleDelete(t.Context(), "wrong-delete", invalid.id, invalid.revision); err == nil {
			t.Fatal("accepted unrelated deletion")
		}
		if _, err := en.ruleCommandStatus("wrong-delete"); err == nil {
			t.Fatal("rejected deletion was recorded")
		}
	}
	if en.rules[rule.ID] != nil || base.executeCalls != 0 {
		t.Fatal("late deletion changed business state")
	}
}

func TestDeleteAliasCorruptionCannotBecomeCompleted(t *testing.T) {
	for _, scenario := range []string{"missing_primary", "different_rule", "different_revision", "different_hash", "alias_chain", "completed_primary"} {
		t.Run(scenario, func(t *testing.T) {
			en, _, rule := scopeFixture(t)
			next := cloneRule(rule)
			next.DeletionCommandID, next.Enabled, next.SchedulingEnabled = "primary", false, false
			next.Revision++
			primary := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "primary", Kind: "delete", State: "accepted", RuleID: rule.ID, Revision: rule.Revision}, RequestHash: "same-hash"}
			alias := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "alias", Kind: "delete", State: "accepted", RuleID: rule.ID, Revision: rule.Revision}, RequestHash: "same-hash", AliasOf: "primary"}
			if err := en.store.Write(func(tx *bolt.Tx) error {
				if err := put(tx, "rules", rule.ID, next); err != nil {
					return err
				}
				if err := putRuleCommand(tx, primary); err != nil {
					return err
				}
				if err := putRuleCommand(tx, alias); err != nil {
					return err
				}
				switch scenario {
				case "missing_primary":
					if err := tx.Bucket([]byte(pendingRuleCommandsBucket)).Delete([]byte(primary.Key)); err != nil {
						return err
					}
					return deleteQualityTaskRow(tx, ruleCommandsBucket, primary.Key)
				case "different_rule":
					alias.RuleID = "another-rule"
				case "different_revision":
					alias.Revision++
				case "different_hash":
					alias.RequestHash = "changed-hash"
				case "alias_chain":
					primary.AliasOf = alias.Key
				case "completed_primary":
					consumed := consumedRuleCommand(*primary)
					return putRuleCommand(tx, &consumed)
				}
				if err := put(tx, ruleCommandsBucket, primary.Key, primary); err != nil {
					return err
				}
				return put(tx, ruleCommandsBucket, alias.Key, alias)
			}); err != nil {
				t.Fatal(err)
			}
			status, err := en.ruleCommandStatus(alias.Key)
			if err != nil || status.State != "awaiting_verification" || status.Deletion != nil {
				t.Fatal("invalid alias claimed an outcome", status, err)
			}
			if _, err := en.TaskProvider().Detail("rule_command:" + alias.Key); err == nil {
				t.Fatal("invalid alias exposed a valid task")
			}
			en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
			if err := en.load(); err == nil {
				t.Fatal("startup accepted damaged delete alias")
			}
			if err := en.store.Get("rules", rule.ID, &Rule{}); err != nil {
				t.Fatal("damaged alias triggered cleanup", err)
			}
		})
	}
}

func TestDeleteAliasCancelledRequestDoesNotInstallAnotherKey(t *testing.T) {
	en, _, rule := scopeFixture(t)
	en.mu.Lock()
	en.scanning = map[string]bool{rule.ID: true}
	en.mu.Unlock()
	primary, err := en.acceptRuleDelete(t.Context(), "primary-cancelled-alias", rule.ID, rule.Revision)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := en.acceptRuleDelete(ctx, "never-accepted-alias", rule.ID, rule.Revision); err == nil {
		t.Fatal("cancelled caller installed alias")
	}
	if _, err := en.ruleCommandStatus("never-accepted-alias"); err == nil {
		t.Fatal("unaccepted alias became queryable")
	}
	en.mu.Lock()
	delete(en.scanning, rule.ID)
	en.mu.Unlock()
	awaitRuleDeletion(t, en, primary.Key)
	en.wg.Wait()
}

func TestDeleteAliasStatusCannotMixBeforeAndAfterCleanup(t *testing.T) {
	en, _, rule := scopeFixture(t)
	next := cloneRule(rule)
	next.DeletionCommandID, next.Enabled, next.SchedulingEnabled = "status-primary", false, false
	next.Revision++
	primary := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "status-primary", Kind: "delete", State: "accepted", RuleID: rule.ID, Revision: rule.Revision}, RequestHash: "status-hash"}
	alias := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "status-alias", Kind: "delete", State: "accepted", RuleID: rule.ID, Revision: rule.Revision}, RequestHash: "status-hash", AliasOf: primary.Key}
	c := changes()
	c.rules[rule.ID], c.ruleCommand = next, primary
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	if err := en.store.Write(func(tx *bolt.Tx) error { return putRuleCommand(tx, alias) }); err != nil {
		t.Fatal(err)
	}
	type result struct {
		receipt *ruleCommandReceipt
		err     error
	}
	done, started := make(chan result, 1), make(chan struct{})
	en.mu.Lock()
	before := en.store.db.Stats().TxN
	go func() { close(started); receipt, err := en.ruleCommandStatus(alias.Key); done <- result{receipt, err} }()
	<-started
	// The old implementation opened its alias read before waiting for this
	// lock. Allow that read to finish, then atomically consume both receipts.
	// A correctly serialized query cannot open its read until cleanup ends.
	deadline := time.NewTimer(50 * time.Millisecond)
	tick := time.NewTicker(time.Millisecond)
awaitRead:
	for {
		stats := en.store.db.Stats()
		if stats.TxN > before && stats.OpenTxN == 0 {
			break
		}
		select {
		case <-deadline.C:
			break awaitRead
		case <-tick.C:
		}
	}
	deadline.Stop()
	tick.Stop()
	err := en.cleanupRuleLocked(rule.ID, nil)
	en.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case observed := <-done:
		if observed.err != nil || observed.receipt == nil || observed.receipt.Key != alias.Key || observed.receipt.State != "completed" || observed.receipt.Error != nil || observed.receipt.Deletion == nil || observed.receipt.Deletion.Stage != "completed" {
			t.Fatal("valid cleanup was reported as uncertain storage", observed.receipt, observed.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("status query did not resume after cleanup")
	}
}
