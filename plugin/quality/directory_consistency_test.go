package quality

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestFreshDirectoryCannotJoinOlderDisplay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := pagedInventory(101)
		h.enter, h.leave = make(chan struct{}, 3), make(chan struct{})
		en := &Engine{host: h, now: time.Now}
		results := make(chan *directorySnapshot, 3)
		read := func(fresh bool) {
			s, err := en.directorySnapshot(t.Context(), "", fresh)
			if err != nil {
				t.Error(err)
			}
			results <- s
		}
		go read(false)
		<-h.enter
		go read(true)
		go read(false)
		synctest.Wait()
		if h.reads.Load() != 1 {
			t.Fatal("concurrent SDK walks escaped the bound")
		}
		close(h.leave)
		counts := map[*directorySnapshot]int{}
		for range 3 {
			counts[<-results]++
		}
		if h.reads.Load() != 2 || len(counts) != 2 || counts[nil] != 0 {
			t.Fatalf("fresh evidence joined prior display: scans=%d snapshots=%d", h.reads.Load(), len(counts))
		}
		cancelled, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := en.directorySnapshot(cancelled, "", true); err == nil || h.reads.Load() != 2 {
			t.Fatal("cancelled revalidation issued a scan")
		}
	})
}

func TestCatalogOrdinalAndRevision(t *testing.T) {
	h := pagedInventory(101)
	en := &Engine{host: h, now: time.Now}
	send := func(prior, ordinal string) map[string]any {
		q := url.Values{"view": {directoryFormat}, "offset": {"0"}, "limit": {"100"}, "fresh": {"1"}}
		if prior != "" {
			q.Set("basis", prior)
			q.Set("ordinal", ordinal)
		}
		data, err := en.targetPage(t.Context(), pluginapi.ManagementRequest{Query: q})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	first := send("", "")["snapshot"].(string)
	last := send(first, "100")
	if last["same_as"] != first || last["target"].(Target).AuthID != "entry-00101" {
		t.Fatal("wrong ordinal")
	}
	en.directory.revision.Add(1)
	changed := send(first, "0")
	if changed["same_as"] != nil || changed["catalog"] == nil {
		t.Fatal("basis survived authority invalidation")
	}
	prior := changed["snapshot"].(string)
	for _, n := range []string{"101", "-1", "0.0", "00", "+0"} {
		data := send(prior, n)
		if data["same_as"] != nil {
			t.Fatalf("noncanonical ordinal %q", n)
		}
		prior = data["snapshot"].(string)
	}
	if h.reads.Load() != 8 {
		t.Fatal("missing current verification")
	}
}

func TestCatalogEdgesAndEncodingLimit(t *testing.T) {
	for _, n := range []int{0, 1, 100, 101, 2000, 8192, 8193} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			h := pagedInventory(n)
			en := &Engine{host: h, now: time.Now}
			q := url.Values{"view": {directoryFormat}, "offset": {"0"}, "limit": {"100"}}
			data, err := en.targetPage(t.Context(), pluginapi.ManagementRequest{Query: q})
			if err != nil || data["total"] != n || h.reads.Load() != 1 {
				t.Fatal("bad count", err)
			}
			if n > 100 && n <= 8192 {
				c, ok := data["catalog"].(*displayCatalog)
				if !ok || len(c.Entries) != n || c.Entries[0].ID != "entry-00001" || c.Entries[n-1].ID != fmt.Sprintf("entry-%05d", n) {
					t.Fatal("missing boundary member")
				}
			} else if data["view"] != nil || len(data["items"].([]Target)) != min(n, 100) {
				t.Fatal("incorrect fallback width")
			}
		})
	}
	for _, count := range []int{512, 513} {
		h := pagedInventory(2000)
		for i := range h.targets {
			h.targets[i].Models = []string{"alias-" + strconv.Itoa(i%count)}
		}
		en := &Engine{host: h, now: time.Now}
		s, err := en.directorySnapshot(t.Context(), "", false)
		if err != nil {
			t.Fatal(err)
		}
		c := s.displayCatalog()
		if count == 512 && (c == nil || len(c.Profiles) != 512) || count == 513 && c != nil {
			t.Fatalf("bad dictionary limit: %d", count)
		}
	}
	rows := make([]Target, 101)
	for i := range rows {
		rows[i] = Target{AuthID: fmt.Sprintf("t-%04d", i), Email: "same@example.test", Provider: "codex", AuthIndex: strconv.Itoa(i), Models: []string{"alias"}}
		if i%2 == 1 {
			rows[i].IsProvider = true
			rows[i].ProviderFamily = "codex"
			rows[i].ProviderName = "演示"
		}
	}
	wire := &directorySnapshot{items: rows}
	if c := wire.displayCatalog(); c == nil || len(c.Profiles) != 2 || c.Entries[0].Index == c.Entries[1].Index {
		t.Fatal("ambiguous membership")
	}
	remaining := catalogBytes - len(wire.catalogWire)
	for _, delta := range []int{-1, 0, 1} {
		rows[0].Email = "same@example.test" + strings.Repeat("x", remaining+delta)
		snap := &directorySnapshot{items: rows}
		if (snap.displayCatalog() != nil) != (delta <= 0) {
			t.Fatalf("wrong byte gate: %d", delta)
		}
		if delta <= 0 && len(snap.catalogWire) != catalogBytes+delta {
			t.Fatal("bad encoded size")
		}
	}
	rows[0].Email = ""
	rows[0].Models = []string{strings.Repeat("<🌏", catalogBytes/4)}
	if (&directorySnapshot{items: rows}).displayCatalog() != nil {
		t.Fatal("alias overflow")
	}
}

func TestConcurrentDirectoryContinuations(t *testing.T) {
	h := pagedInventory(2000)
	for i := range h.targets {
		h.targets[i].Models = []string{strconv.Itoa(i % 513)}
	}
	en := &Engine{host: h, now: time.Now}
	head, _ := directoryPage(t, en, 0, "")
	var wg sync.WaitGroup
	for lane := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for offset := (lane + 1) * 100; offset < 2000; offset += 400 {
				q := url.Values{"limit": {"100"}, "snapshot": {head}, "offset": {strconv.Itoa(offset)}}
				res := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: "GET", Path: "/targets", Query: q})
				var got struct {
					Snapshot             string
					Total, Offset, Limit int
					Items                []Target
				}
				if res.StatusCode != 200 || json.Unmarshal(res.Body, &got) != nil || got.Snapshot != head || got.Total != 2000 || got.Offset != offset ||
					got.Limit != 100 || len(got.Items) != 100 || got.Items[0].AuthID != fmt.Sprintf("entry-%05d", offset+1) {
					t.Error("mixed or incomplete continuation", offset)
				}
			}
		}()
	}
	wg.Wait()
	if h.reads.Load() != 1 {
		t.Fatal("additional SDK inventory scans", h.reads.Load())
	}
}

func TestPinnedCapabilitiesOwnAllNestedValues(t *testing.T) {
	h := pagedInventory(101)
	modes := &thinkingOptions{Modes: []string{"persistent"}, Levels: []string{"high"}}
	h.targets[0].Reasoning = map[string]*thinkingOptions{"gpt-6.3-astra": modes, "unsupported": nil}
	en := &Engine{host: h, now: time.Now}
	s, err := en.directorySnapshot(t.Context(), "", false)
	if err != nil {
		t.Fatal(err)
	}
	modes.Modes[0] = "changed"
	modes.Levels[0] = "changed"
	kept := s.items[100].Reasoning.(map[string]*thinkingOptions)
	if kept["gpt-6.3-astra"].Modes[0] != "persistent" || kept["gpt-6.3-astra"].Levels[0] != "high" || kept["unsupported"] != nil {
		t.Fatal("an SDK capability update mutated the pinned snapshot")
	}
}

func TestDirectoryConnectionChangeRetiresCatalogAndPages(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en := &Engine{host: f.host, now: time.Now}
	s := &directorySnapshot{id: ID(), created: time.Now(), connection: en.directoryConnection()}
	en.directory.recent = []*directorySnapshot{s}
	if _, err := en.directorySnapshot(t.Context(), s.id, false); err != nil {
		t.Fatal(err)
	}
	m := f.host.Management
	m.mu.Lock()
	m.status.Revision++
	m.mu.Unlock()
	if _, err := en.directorySnapshot(t.Context(), s.id, false); err != errDirectoryExpired {
		t.Fatal("revision did not expire the token")
	}
	s.connection = en.directoryConnection()
	m.mu.Lock()
	m.status.State = "invalid"
	m.mu.Unlock()
	if _, err := en.directorySnapshot(t.Context(), s.id, false); err != errDirectoryExpired {
		t.Fatal("state did not expire the token")
	}
}
