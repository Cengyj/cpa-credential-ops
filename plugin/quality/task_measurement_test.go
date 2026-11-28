package quality

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

// Run explicitly to compare source-level synthetic history costs. This is not
// a native CPA RSS measurement or a throughput claim for a real account.
func TestTaskHistoryMeasurement(t *testing.T) {
	if os.Getenv("TASK_QUERY_MEASURE") != "1" {
		t.Skip("set TASK_QUERY_MEASURE=1 for the fixed 500-row fixture")
	}
	store, err := OpenStore(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(func(tx *bolt.Tx) error {
		for i := 0; i < 500; i++ {
			r := &Run{ID: fmt.Sprintf("%04d", i), Source: "manual_test", Status: "completed", CreatedAt: time.Unix(int64(i), 0), Config: Frozen{RunConfig: RunConfig{Models: []string{"fixture"}, Samples: 1}}, Samples: []Sample{{ExecutionStatus: "completed", Output: strings.Repeat("fixture-answer ", 8192)}}}
			if err := put(tx, "runs", r.ID, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	runs := map[string]*Run{}
	if err := store.All("runs", func(raw []byte) error {
		var r Run
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		runs[r.ID] = &r
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	load := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	en := &Engine{store: store, ctx: context.Background(), runs: runs}
	provider := []taskquery.Provider{en.TaskProvider()}
	full, err := en.QueryRuns(url.Values{"limit": {"30"}})
	if err != nil {
		t.Fatal(err)
	}
	compact, err := taskquery.Query(url.Values{"limit": {"30"}}, provider, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	fullBytes, _ := json.Marshal(full)
	compactBytes, _ := json.Marshal(compact)
	measure := func(fn func()) (time.Duration, time.Duration) {
		times := make([]time.Duration, 100)
		for i := range times {
			start := time.Now()
			fn()
			times[i] = time.Since(start)
		}
		slices.Sort(times)
		return times[49], times[94]
	}
	oldP50, oldP95 := measure(func() { _, _ = en.QueryRuns(url.Values{"limit": {"30"}, "view": {"summary"}}) })
	newP50, newP95 := measure(func() { _, _ = taskquery.Query(url.Values{"limit": {"30"}}, provider, time.Now()) })
	t.Logf("fixture=500x122880B-answer retained_heap_delta=%d load=%s page30_full_json=%d task_json=%d existing_summary_p50=%s p95=%s task_index_p50=%s p95=%s", int64(after.HeapAlloc)-int64(before.HeapAlloc), load, len(fullBytes), len(compactBytes), oldP50, oldP95, newP50, newP95)
	runtime.KeepAlive(runs)
}
