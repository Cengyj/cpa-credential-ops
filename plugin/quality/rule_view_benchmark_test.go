package quality

import (
	"context"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
)

// Keep the client out of the timed path. Only the outer cursor is needed for
// a segmented response. Controls read exactly ten legacy pages from Handle.
func BenchmarkRuleRead(b *testing.B) {
	for _, mode := range []string{"legacy", "first", "unchanged", "changed", "segmented", "cancelled"} {
		b.Run(mode, func(b *testing.B) {
			en := readViewEngine(b, 1000)
			if mode == "segmented" {
				for _, r := range en.rules {
					r.ReviewStandard = strings.Repeat("目录", 200)
				}
			}
			q := url.Values{"limit": {"100"}, "offset": {"0"}}
			if mode != "legacy" {
				q.Set("view", "rules-v1")
			}
			ctx := b.Context()
			if mode == "cancelled" {
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			}
			if mode == "unchanged" || mode == "changed" {
				first, _, _, _ := ruleRead(b, en, true, "", nil)
				if first.Snapshot != "" {
					q.Set("basis", first.Snapshot)
				}
			}
			var totalBytes, reads int64
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if mode == "changed" {
					en.rules["bench-rule-0999"].Name = "Version " + strconv.Itoa(i)
				}
				q.Set("offset", "0")
				q.Del("snapshot")
				for offset := 0; ; {
					reply := ruleRequest(ctx, en, q)
					totalBytes += int64(len(reply.Body))
					reads++
					if mode == "cancelled" {
						break
					}
					if reply.StatusCode != 200 {
						b.Fatal(reply.StatusCode)
					}
					if mode == "legacy" || !strings.Contains(string(reply.Body[:min(len(reply.Body), 128)]), `"rules-v1"`) {
						offset += 100
						if offset == 1000 {
							break
						}
						q.Set("offset", strconv.Itoa(offset))
						continue
					}
					if mode == "first" {
						break
					}
					b.StopTimer()
					var pkt testRulePacket
					if json.Unmarshal(reply.Body, &pkt) != nil || pkt.Snapshot == "" {
						b.Fatal("invalid snapshot")
					}
					if q.Get("basis") != "" {
						q.Set("basis", pkt.Snapshot)
					}
					done := pkt.SameAs != "" || pkt.Offset+len(pkt.Part) == pkt.Size
					if !done {
						q.Set("snapshot", pkt.Snapshot)
						q.Set("offset", strconv.Itoa(pkt.Offset+len(pkt.Part)))
					}
					b.StartTimer()
					if done {
						break
					}
				}
			}
			b.ReportMetric(float64(reads)/float64(b.N), "GET/op")
			b.ReportMetric(float64(totalBytes)/float64(b.N), "body-B/op")
		})
	}
}

// Sample observed waiting on a concurrent reader outside the throughput benchmark.
func TestRuleReadCostProbe(t *testing.T) {
	en := readViewEngine(t, 1000)
	for _, version := range []string{"", "rules-v1"} {
		var waits []int64
		var wg sync.WaitGroup
		stop := make(chan struct{})
		ready := make(chan struct{})
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				start := time.Now()
				en.mu.Lock()
				wait := time.Since(start)
				en.mu.Unlock()
				waits = append(waits, wait.Nanoseconds())
				if len(waits) == 1 {
					close(ready)
				}
				time.Sleep(10 * time.Microsecond)
			}
		}()
		<-ready
		runtime.GC()
		var base, m runtime.MemStats
		runtime.ReadMemStats(&base)
		maxHeap := base.HeapAlloc
		for i := 0; i < 21; i++ {
			_, result, _, _ := ruleRead(t, en, version != "", "", nil)
			if len(result.Items) != 1000 {
				t.Fatal("incomplete view")
			}
			runtime.ReadMemStats(&m)
			maxHeap = max(maxHeap, m.HeapAlloc)
		}
		close(stop)
		wg.Wait()
		slices.Sort(waits)
		if len(waits) == 0 {
			t.Fatal("no lock samples")
		}
		t.Logf("view=%q probes=%d p50_ns=%d p95_ns=%d max_ns=%d sampled_heap_delta=%d", version, len(waits), waits[(len(waits)-1)/2], waits[(len(waits)*95+99)/100-1], waits[len(waits)-1], maxHeap-base.HeapAlloc)
	}
}
