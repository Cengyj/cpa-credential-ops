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
		if state == "attention" && (!row.OutcomeUnknown || !row.NeedsAttention) {
			t.Fatal("unknown external write lost quarantine state")
		}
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
