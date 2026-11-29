package quality

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

func TestTaskProjectionKeepsExecutionJudgmentAndBodySeparate(t *testing.T) {
	for _, tc := range []struct {
		name, status, verdict    string
		failed, success, unknown int
	}{{"upstream 500", "failed", "unknown", 1, 0, 1}, {"legacy error", "error", "unknown", 1, 0, 1}, {"manual unjudged", "completed", "unknown", 0, 1, 1}, {"refusal", "refused", "incorrect", 0, 0, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			r := Run{ID: "task", Source: "manual_test", Status: "completed", Config: Frozen{RunConfig: RunConfig{Models: []string{"model"}, Samples: 1, Prompt: "private prompt"}}, Samples: []Sample{{ExecutionStatus: tc.status, QualityVerdict: tc.verdict, Output: strings.Repeat("private answer", 10000), Error: "private error"}}}
			if tc.status == "completed" {
				r.Samples[0].Error = ""
			}
			row := runTask(&r)
			raw, err := json.Marshal(row)
			if err != nil {
				t.Fatal(err)
			}
			if row.Progress.Failed != tc.failed || row.Progress.Succeeded != tc.success || row.Quality.Unknown != tc.unknown || strings.Contains(string(raw), "private") {
				t.Fatalf("projection mixed outcomes or exposed body: %s", raw)
			}
			if tc.failed > 0 && (!row.NeedsAttention || !strings.Contains(row.Summary, "1 项失败")) {
				t.Fatal("completed status concealed failed sample")
			}
		})
	}
}

func TestTaskIndexAtomicityRebuildAndAuthorityDeletion(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := Run{ID: "one", Source: "manual_test", Status: "completed", CreatedAt: time.Now().UTC()}
	if err := store.Put("runs", r.ID, &r); err != nil {
		t.Fatal(err)
	}
	var source []byte
	if err := store.db.View(func(tx *bolt.Tx) error { source = bytes.Clone(tx.Bucket([]byte("runs")).Get([]byte(r.ID))); return nil }); err != nil {
		t.Fatal(err)
	}
	rollback := errors.New("rollback")
	if err := store.Write(func(tx *bolt.Tx) error {
		r.Status = "failed"
		if err := put(tx, "runs", r.ID, &r); err != nil {
			return err
		}
		return rollback
	}); !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if err := store.db.View(func(tx *bolt.Tx) error {
		row, err := taskquery.FindIndex(tx, "quality_run:one")
		if row.Status != "completed" {
			t.Fatal("uncommitted projection escaped")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(taskquery.IndexBucket)).Put([]byte("broken"), []byte("bad"))
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.db.View(func(tx *bolt.Tx) error {
		if !bytes.Equal(source, tx.Bucket([]byte("runs")).Get([]byte("one"))) {
			t.Fatal("projection rebuild changed authority")
		}
		_, err := taskquery.FindIndex(tx, "quality_run:one")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("runs")).Delete([]byte("one")) }); err != nil {
		t.Fatal(err)
	}
	if err := store.db.View(func(tx *bolt.Tx) error { _, err := taskquery.FindIndex(tx, "quality_run:one"); return err }); !errors.Is(err, taskquery.ErrNotFound) {
		t.Fatal("deleted authority still discovered", err)
	}
}

func TestDirectTaskDetailChecksItsOwnProjectionAndSource(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	en := &Engine{store: store, ctx: context.Background()}
	r := &Run{ID: "specific", Source: "manual_test", Status: "queued"}
	if err := store.Put("runs", r.ID, r); err != nil {
		t.Fatal(err)
	}
	// A damaged unrelated display row can prevent a complete list, but it
	// must not prevent reading the one task being reconciled by its ID.
	if err := store.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte(taskquery.IndexBucket)).Put([]byte("unrelated"), []byte("damaged projection"))
	}); err != nil {
		t.Fatal(err)
	}
	en.taskFault.Store(true)
	task := en.TaskProvider()
	row, err := task.Detail("quality_run:" + r.ID)
	if err != nil || row.Status != "awaiting_verification" || !row.OutcomeUnknown || row.Active {
		t.Fatalf("faulted task detail: %+v, %v", row, err)
	}
	if err := store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("runs")).Delete([]byte(r.ID)) }); err != nil {
		t.Fatal(err)
	}
	if _, err := task.Detail("quality_run:" + r.ID); !errors.Is(err, taskquery.ErrNotFound) {
		t.Fatal("stale detail after deleting the authority row", err)
	}
}

func TestTaskQueryDoesNotWaitForQualityEngineLock(t *testing.T) {
	store, err := OpenStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	en := &Engine{store: store, ctx: context.Background()}
	en.mu.Lock()
	defer en.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := taskquery.Query(url.Values{}, []taskquery.Provider{en.TaskProvider()}, time.Now())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("task query waited for global quality lock")
	}
}

func TestTaskProjectionOmitsUnknownLegacyTotal(t *testing.T) {
	row := runTask(&Run{ID: "legacy", Status: "completed", Samples: []Sample{{ExecutionStatus: "completed"}}})
	if row.Progress.Total != nil || row.Progress.Completed != 1 {
		t.Fatal("legacy task invented total from incomplete configuration")
	}
}

func TestTaskProjectionKeepsPendingCredentialWritesActive(t *testing.T) {
	for _, state := range []string{"disable_pending", "delete_pending", "restore_pending", "attention", "disabled"} {
		row := dispositionTask(&CredentialDisposition{ActionID: "write", State: state})
		if row.Active != (pendingCredentialAction(state) != "") {
			t.Fatalf("%s has wrong activity: %#v", state, row)
		}
		if row.Active && (row.OutcomeUnknown || row.NeedsAttention) {
			t.Fatalf("%s requested operator reconciliation while the write was still running", state)
		}
		if state == "attention" && (!row.OutcomeUnknown || !row.NeedsAttention) {
			t.Fatal("unknown external write lost quarantine state")
		}
	}
}

func TestInterruptedQueuedTaskKeepsDispatchEvidenceAcrossReopen(t *testing.T) {
	for _, shutdown := range []string{"graceful", "ungraceful"} {
		t.Run(shutdown, func(t *testing.T) {
			en, host := lifeFixture(t)
			cfg := en.cfg
			now := time.Now().UTC()
			en.now = func() time.Time { return now }
			queued, err := en.Submit(t.Context(), lifeConfig())
			if err != nil {
				t.Fatal(err)
			}
			change := changes()
			change.runs["prior-running"] = &Run{ID: "prior-running", CreatedAt: now, Status: "running", Source: "manual_test"}
			change.runs["legacy"] = &Run{ID: "legacy", CreatedAt: now, CompletedAt: &now, Status: "interrupted", Source: "manual_test"}
			change.runs["matching-text-only"] = &Run{ID: "matching-text-only", CreatedAt: now, CompletedAt: &now,
				Status: "interrupted", Source: "manual_test", Error: interruptedBeforeDispatchMessage}
			if err = en.commitLocked(change); err != nil {
				t.Fatal(err)
			}
			if shutdown == "graceful" {
				err = en.Close()
			} else {
				// Leave the durable rows in their last state without running engine shutdown.
				err = en.store.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			for open := 1; open <= 2; open++ {
				restored, err := New(cfg, host)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = restored.Close() })
				p := restored.TaskProvider()
				for _, id := range []string{queued.ID, "prior-running", "legacy", "matching-text-only"} {
					var source Run
					if err := restored.store.Get("runs", id, &source); err != nil || source.InterruptedBeforeDispatch != (id == queued.ID) ||
						(id == queued.ID || id == "matching-text-only") && source.Error != interruptedBeforeDispatchMessage {
						t.Fatalf("open %d %s: durable dispatch evidence or display message incorrect", open, id)
					}
					row, err := p.Detail("quality_run:" + id)
					wantUnknown := id != queued.ID
					if err != nil || row.Active || row.Status != "interrupted" || !row.NeedsAttention || row.OutcomeUnknown != wantUnknown ||
						row.CompletedAt == nil || strings.Contains(row.Summary, "未派发") == wantUnknown {
						t.Fatalf("open %d %s: interrupted state or dispatch outcome incorrect: %+v, %v", open, id, row, err)
					}
				}
				if err = restored.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if len(host.calls) != 0 {
				t.Fatal("interrupted tasks made an upstream call after restart")
			}
		})
	}
}

func TestRecoveryRunExposesUnknownWriteInAttentionFilter(t *testing.T) {
	en, _, rule := scopeFixture(t)
	now := en.now()
	for _, status := range []string{"credential_action_uncertain", "credential_action_attention", "credential_restored"} {
		run := &Run{ID: status, Source: "scheduled_probe", Status: "completed", CompletedAt: &now,
			Config: Frozen{RuleID: rule.ID}, ActionStatus: status, Samples: []Sample{{ExecutionStatus: "completed", QualityVerdict: "correct"}}}
		if err := en.store.Put("runs", run.ID, run); err != nil {
			t.Fatal(err)
		}
		p := en.TaskProvider()
		row, err := p.Detail("quality_run:" + run.ID)
		if err != nil || row.OutcomeUnknown != (status == "credential_action_uncertain") || row.NeedsAttention != (status != "credential_restored") ||
			row.Active || row.Progress.Succeeded != 1 || row.Quality.Correct != 1 {
			t.Fatalf("misleading %s projection: %+v, %v", status, row, err)
		}
	}
	page, err := taskquery.Query(url.Values{"state": {"attention"}}, []taskquery.Provider{en.TaskProvider()}, now)
	if err != nil || page.Partial || page.Counts.Total != 2 {
		t.Fatalf("missing runs awaiting handling review: %+v, %v", page, err)
	}
}

func BenchmarkTaskProjectionPage500(b *testing.B) {
	store, err := OpenStore(b.TempDir(), 0)
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	en := &Engine{store: store, ctx: context.Background(), runs: map[string]*Run{}}
	output := strings.Repeat("large answer ", 8192)
	if err := store.Write(func(tx *bolt.Tx) error {
		for i := 0; i < 500; i++ {
			r := &Run{ID: fmt.Sprintf("%04d", i), Status: "completed", Source: "manual_test", CreatedAt: time.Unix(int64(i), 0), Samples: []Sample{{ExecutionStatus: "completed", Output: output}}}
			en.runs[r.ID] = r
			if err := put(tx, "runs", r.ID, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	marker := &CredentialDisposition{AuthID: "bench-target", ActionID: "bench-action", RunID: "0412", State: "disabled"}
	if err := store.Put("meta", dispositionPrefix+marker.AuthID, marker); err != nil {
		b.Fatal(err)
	}
	b.Run("detail-by-action-id", func(b *testing.B) {
		provider := en.TaskProvider()
		b.ReportAllocs()
		for b.Loop() {
			row, err := provider.Detail("quality_action:bench-action")
			if err != nil || row.Object.ID != marker.AuthID || row.ParentRef != "quality_run:0412" {
				b.Fatalf("unexpected action detail %q: %v", row.Ref, err)
			}
		}
	})
	b.Run("detail-by-run-id", func(b *testing.B) {
		provider := en.TaskProvider()
		b.ReportAllocs()
		for b.Loop() {
			row, err := provider.Detail("quality_run:0412")
			if err != nil || row.ID != "0412" {
				b.Fatalf("unexpected detail %q: %v", row.ID, err)
			}
		}
	})
	b.Run("existing-run-summary", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := en.QueryRuns(url.Values{"view": {"summary"}, "limit": {"30"}}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("unified-task-index", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := taskquery.Query(url.Values{"limit": {"30"}}, []taskquery.Provider{en.TaskProvider()}, time.Now()); err != nil {
				b.Fatal(err)
			}
		}
	})
}
