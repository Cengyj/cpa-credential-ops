package quality

import (
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

func TestGroupActionMarkerPagesIdentifyEachMember(t *testing.T) {
	en, _, _ := retainedProviderGroup(t)
	c := changes()
	for _, d := range en.managed {
		c.dispositions = append(c.dispositions, d)
	}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	p := en.TaskProvider()
	query := url.Values{"kind": {"credential_action"}, "limit": {"1"}}
	seen := map[string]bool{}
	memberRefs := map[string]string{}
	for range 2 {
		page, err := taskquery.Query(query, []taskquery.Provider{p}, en.now())
		if err != nil || page.Counts.Total != 2 || len(page.Items) != 1 {
			t.Fatalf("inconsistent group pagination: %#v, %v", page, err)
		}
		row := page.Items[0]
		detail, err := p.Detail(row.Ref)
		if err != nil || detail.Object.ID != row.Object.ID || seen[row.Object.ID] {
			t.Fatal("group action detail resolves to another member", row.Object.ID, detail.Object.ID, err)
		}
		seen[row.Object.ID] = true
		memberRefs[row.Object.ID] = row.Ref
		query.Set("cursor", page.NextCursor)
	}
	legacy, err := p.Detail("quality_action:original-answer-action")
	if err != nil || !seen[legacy.Object.ID] {
		t.Fatal("historical action deep link lost", err)
	}
	for _, id := range []string{"a", "b"} {
		replacement := *en.managed[id]
		replacement.ActionID = "replacement-" + id
		replacement.Snapshot.ProviderMechanism = "excluded_models"
		next := changes()
		next.disposition = &replacement
		if err := en.commitLocked(next); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Detail(memberRefs[id]); !errors.Is(err, taskquery.ErrNotFound) {
			t.Fatal("old member link changed object", id, err)
		}
		group, err := p.Detail("quality_action:original-answer-action")
		if id == "a" && (err != nil || group.Object.ID != "b" || group.Ref != "quality_action:original-answer-action") {
			t.Fatal("legacy group link lost surviving member", group, err)
		}
		if id == "b" && !errors.Is(err, taskquery.ErrNotFound) {
			t.Fatal("obsolete group link survived its last member", err)
		}
	}
}

func TestActionParentRefRequiresVisibleEvidence(t *testing.T) {
	en, _, rule := scopeFixture(t)
	now := en.now()
	c := changes()
	c.runs["proof"] = &Run{ID: "proof", Config: Frozen{RuleID: rule.ID}, Source: "scheduled_probe", Status: "completed", CompletedAt: &now}
	c.disposition = &CredentialDisposition{AuthID: "fixture", RuleID: rule.ID, RunID: "proof", ActionID: "action", State: "disabled"}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	p := en.TaskProvider()
	for _, available := range []bool{true, false} {
		d, err := p.Detail("quality_action:action")
		if err != nil || (d.ParentRef != "") != available {
			t.Fatal("detail links to unavailable evidence", d.ParentRef, err)
		}
		if err := p.Scan(func(row taskquery.Summary) error {
			if row.Ref == d.Ref && row.ParentRef != d.ParentRef {
				return errors.New("list/detail disagree about evidence")
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if available {
			if _, err := en.clearRuleHistory(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestAutomaticRetentionRetiresCommandLinks(t *testing.T) {
	for _, mode := range []string{"count", "days", "reopened-count"} {
		t.Run(mode, func(t *testing.T) {
			en, _, rule := scopeFixture(t, scopedTarget("one", "a", "b"))
			for i, key := range []string{"first", "second"} {
				if _, err := en.acceptRuleRun(t.Context(), key, rule.ID, rule.Revision); err != nil {
					t.Fatal(err)
				}
				en.wg.Wait()
				for task := en.nextRunnableLocked(); task != nil; task = en.nextRunnableLocked() {
					en.executeTask(task)
				}
				now := en.now().Add(24 * time.Hour)
				en.now = func() time.Time { return now }
				if i == 0 && mode == "reopened-count" {
					en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
					if err := en.load(); err != nil {
						t.Fatal(err)
					}
				}
			}
			current := cloneRule(en.rules[rule.ID])
			current.MaxResults, current.RetentionDays = 2, 0
			if mode == "days" {
				current.MaxResults, current.RetentionDays = 0, 1
			}
			c := changes()
			c.rules[current.ID] = current
			if err := en.commitLocked(c); err != nil {
				t.Fatal(err)
			}
			before, err := en.ruleCommandStatus("first")
			if err != nil || before.Result.BatchID == "" {
				t.Fatal(before, err)
			}
			if err := en.Prune(en.now().Add(48 * time.Hour)); err != nil {
				t.Fatal(err)
			}
			old, err := en.ruleCommandStatus("first")
			if err != nil || len(en.runs) != 1 || !old.ResultsCleared || old.Result.BatchID != "" || old.Result.Count != 1 {
				t.Fatal("retention left expired dispatch or removed surviving child", len(en.runs), old, err)
			}
			latest, err := en.ruleCommandStatus("second")
			if err != nil || latest.ResultsCleared || latest.Result.BatchID == "" {
				t.Fatal("lost surviving dispatch", latest, err)
			}
		})
	}
}

func TestIncompleteLegacyOwnershipStoreCannotMigrate(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(func(tx *bolt.Tx) error {
		if err := tx.Bucket([]byte("meta")).Put([]byte("schema"), []byte("1")); err != nil {
			return err
		}
		return tx.DeleteBucket([]byte("rules"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := OpenStore(dir, 0)
	if err == nil {
		next.Close()
		t.Fatal("missing legacy ownership bucket was silently recreated")
	}
}

func TestLoadRejectsMisboundOwnerAndEvidence(t *testing.T) {
	for _, bucket := range []string{"rules", "runs"} {
		t.Run(bucket, func(t *testing.T) {
			en, _, rule := scopeFixture(t)
			if bucket == "rules" {
				next := cloneRule(rule)
				next.ActionID, next.AuthID = "retained", "historical"
				if err := en.store.Put(bucket, "unrelated-owner", next); err != nil {
					t.Fatal(err)
				}
			} else if err := en.store.Put(bucket, "other-record", &Run{ID: "proof", Config: Frozen{RuleID: rule.ID}, Status: "completed"}); err != nil {
				t.Fatal(err)
			}
			en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
			if err := en.load(); err == nil {
				t.Fatal("accepted row whose storage key disagrees with its identity")
			}
		})
	}
}

func TestRetainedIndependentMarkerWithoutOwnerRuleProtectsAllDependencies(t *testing.T) {
	en, host, _ := scopeFixture(t, scopedTarget("paused", "a", "b"), scopedTarget("other", "a", "b"))
	old := en.now().Add(-365 * 24 * time.Hour)
	d := &CredentialDisposition{AuthID: "paused", RuleID: "historical-owner", ActionID: "pause-action", Operation: "pause_credential", State: "disabled", RunID: "historical-evidence"}
	c := changes()
	c.disposition = d
	c.runs[d.RunID] = &Run{ID: d.RunID, Source: "scheduled_probe", Status: "completed", Config: Frozen{RuleID: d.RuleID}, CreatedAt: old, CompletedAt: &old}
	c.runs["earlier-owner-evidence"] = &Run{ID: "earlier-owner-evidence", Source: "scheduled_probe", Status: "completed", Config: Frozen{RuleID: d.RuleID}, CreatedAt: old, CompletedAt: &old}
	c.intent = &Action{OwnerPlugin: "model-quality", AuthID: d.AuthID, ActionID: d.ActionID, RuleID: d.RuleID, EvidenceRunID: "earlier-owner-evidence"}
	c.audits = []Audit{{ID: "pause-audit", RuleID: d.RuleID, ActionID: d.ActionID, Time: old}}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	if err := en.load(); err != nil {
		t.Fatal(err)
	}
	for _, config := range []RunConfig{{AuthID: "paused"}, {AuthID: "other", ControlAuthID: "paused"}, {AuthID: "other", Judge: Judge{Mode: "llm", AuthID: "paused"}}} {
		if en.checkTargetsForRunLocked(config, host.targets, false) == nil {
			t.Errorf("historical pause did not protect %+v", config)
		}
	}
	targets, err := en.visibleTargets(t.Context())
	if err != nil || len(targets) != 2 || targets[1].AuthID != "paused" || !targets[1].RetainedPause || targets[0].RetainedPause {
		t.Errorf("target has no retained pause: %v", err)
	}
	actions, err := en.Actions(t.Context())
	if err != nil || len(actions) != 1 || actions[0].ActionID != d.ActionID || actions[0].Status != "retained_unverified" {
		t.Errorf("retained action absent: %v", err)
	}
	if _, err := en.clearRuleHistory(); err != nil {
		t.Fatal(err)
	}
	if err := en.Prune(en.now()); err != nil {
		t.Fatal(err)
	}
	if en.runs["earlier-owner-evidence"] == nil || en.runs["earlier-owner-evidence"].HistoryCleared || en.runs[d.RunID] == nil || en.runs[d.RunID].HistoryCleared || en.store.Get("audit", "pause-audit", &Audit{}) != nil {
		t.Error("cleanup removed active historical pause evidence")
	}
	if host.executeCalls != 0 {
		t.Fatal("unexpected execution")
	}
}
