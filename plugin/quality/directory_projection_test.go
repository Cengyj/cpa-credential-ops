package quality

import (
	"context"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestDisplayCatalogAndFreshSelection(t *testing.T) {
	h := pagedInventory(2000)
	now := time.Now()
	en := &Engine{host: h, now: func() time.Time { return now }}
	for i := range h.targets {
		item := &h.targets[i]
		item.Provider = "codex"
		item.AuthIndex = "slot-" + strconv.Itoa(i)
		item.Email = "entry" + strconv.Itoa(i) + "@example.test"
		item.IdentityVersion = "v" + strconv.Itoa(i)
		item.Reasoning = map[string]*thinkingOptions{"fake-model": {Levels: []string{"high"}}, "unknown": nil}
	}
	type response struct {
		Snapshot  string          `json:"snapshot"`
		View      string          `json:"view"`
		SameAs    string          `json:"same_as"`
		Ordinal   int             `json:"ordinal"`
		Target    *Target         `json:"target"`
		Catalog   *displayCatalog `json:"catalog"`
		Items     []Target        `json:"items"`
		Total     int             `json:"total"`
		Providers bool            `json:"provider_directory_verified"`
	}
	read := func(basis string) response {
		t.Helper()
		q := url.Values{"limit": {"100"}, "offset": {"0"}, "view": {directoryFormat}}
		if basis != "" {
			q.Set("basis", basis)
			q.Set("fresh", "1")
			q.Set("ordinal", "1999")
		}
		out := en.Handle(context.Background(), pluginapi.ManagementRequest{Method: "GET", Path: "/targets", Query: q})
		var r response
		if out.StatusCode != 200 || json.Unmarshal(out.Body, &r) != nil || !r.Providers || r.Total != 2000 || r.Snapshot == "" {
			t.Fatalf("catalog status=%d", out.StatusCode)
		}
		return r
	}
	before := read("")
	if before.Catalog == nil || len(before.Catalog.Entries) != 2000 || len(before.Catalog.Profiles) != 1 || before.View != directoryFormat {
		t.Fatal("missing compact catalog")
	}
	// Reconstruct all public JSON fields and compare with the ordinary paginated view.
	for offset := 0; offset < 2000; offset += 100 {
		_, page := directoryPage(t, en, offset, before.Snapshot)
		for j, expected := range page {
			entry := before.Catalog.Entries[offset+j]
			row := before.Catalog.Profiles[entry.Profile]
			row.AuthID, row.AuthIndex, row.IdentityVersion, row.Email = entry.ID, entry.Index, entry.Version, entry.Email
			if !reflect.DeepEqual(expected, row) {
				t.Fatalf("row %d differs", offset+j)
			}
		}
	}
	fresh := read(before.Snapshot)
	if fresh.SameAs != before.Snapshot || fresh.Snapshot == before.Snapshot || fresh.Catalog != nil || fresh.Target == nil || fresh.Target.AuthID != before.Catalog.Entries[1999].ID || h.reads.Load() != 2 {
		t.Fatal("unchanged catalog skipped current host evidence")
	}
	h.targets[0].IdentityVersion = "replacement"
	changed := read(fresh.Snapshot)
	if changed.SameAs != "" || changed.Catalog == nil || changed.Catalog.Entries[1999].Version != "replacement" {
		t.Fatal("replacement not published")
	}
	h.targets[1].QualityPaused = true
	restricted := read(changed.Snapshot)
	if restricted.Catalog == nil || len(restricted.Catalog.Profiles) != 2 {
		t.Fatal("restriction hidden by prior catalog")
	}
	now = now.Add(directoryContinuationTTL)
	expired := read(restricted.Snapshot)
	if expired.Catalog == nil || expired.SameAs != "" {
		t.Fatal("expired basis reused")
	}
	for i := range h.targets {
		h.targets[i].Models = []string{"unique-" + strconv.Itoa(i)}
	}
	legacy := read(expired.Snapshot)
	if legacy.View != "" || len(legacy.Items) != 100 || legacy.Catalog != nil {
		t.Fatal("high entropy must fall back to regular pages")
	}
}

func TestCatalogRejectsAmbiguousUnboundedAndPartialData(t *testing.T) {
	for _, kind := range []string{"duplicate", "empty", "oversized", "out-of-order", "few"} {
		items := make([]Target, 110)
		for i := range items {
			items[i].AuthID = "a" + strconv.Itoa(100+i)
		}
		switch kind {
		case "duplicate":
			items[1].AuthID = items[0].AuthID
		case "empty":
			items[0].AuthID = " "
		case "oversized":
			items[0].Email = strings.Repeat("x", catalogBytes)
		case "out-of-order":
			items[1].AuthID = "a000"
		case "few":
			items = items[:100]
		}
		if (&directorySnapshot{items: items}).displayCatalog() != nil {
			t.Fatalf("accepted %s", kind)
		}
	}
}

// Changing a profile must never overwrite a prior entry in the encoder's
// scratch buffer. Include absent, null, empty and explicitly configured modes.
func TestCatalogProfilesRoundTripDistinctEvidence(t *testing.T) {
	const model = "gpt-6.3-astra"
	var rows []Target
	for i := range 240 {
		row := Target{AuthID: strconv.Itoa(1000 + i), AuthIndex: "slot", IdentityVersion: "v1",
			Models: []string{model}, Provider: "codex", EffectiveAvailable: true}
		switch i % 12 {
		case 0:
			row.Reasoning = map[string]*thinkingOptions{}
		case 1:
			row.Reasoning = map[string]*thinkingOptions{model: nil}
		case 2:
			row.Reasoning = map[string]*thinkingOptions{model: {}}
		case 3:
			row.Reasoning = map[string]*thinkingOptions{model: {Modes: []string{"persistent"}}}
		case 4:
			row.Reasoning = map[string]*thinkingOptions{model: {Levels: []string{"high"}}}
		case 5:
			row.Reasons = []string{}
		case 6:
			row.RetainedPause = true
		case 7:
			row.HandlingStateReason = "fixture"
		case 8:
			row.ErrorPolicyBlock = &ScopeSkipDetail{Code: "test", Reason: "example"}
		case 9:
			row.ManualProbeAvailable = true
		case 10:
			row.ManualProbeModels = []string{"a", "b"}
		}
		rows = append(rows, row)
	}
	directory := &directorySnapshot{items: rows}
	catalog := directory.displayCatalog()
	if catalog == nil || len(catalog.Profiles) != 12 || len(catalog.Entries) != len(rows) {
		t.Fatal("ambiguous catalog profiles")
	}
	for i, entry := range catalog.Entries {
		row := catalog.Profiles[entry.Profile]
		row.AuthID, row.AuthIndex, row.Email, row.IdentityVersion = entry.ID, entry.Index, entry.Email, entry.Version
		if !reflect.DeepEqual(row, rows[i]) {
			t.Fatalf("profile %d no longer reconstructs row %d", entry.Profile, i)
		}
	}
}

// BenchmarkDirectoryWire exercises the public handler, including serialization
// and continuation parsing. Browser rendering and simulated RTT are separate.
func BenchmarkDirectoryWire(b *testing.B) {
	for _, mode := range []string{"legacy", "catalog", "fresh-unchanged", "fresh-changed", "high-entropy"} {
		b.Run(mode, func(b *testing.B) {
			h := pagedInventory(2000)
			now := time.Now()
			en := &Engine{host: h, now: func() time.Time { return now }}
			for i := range h.targets {
				row := &h.targets[i]
				row.Provider, row.AuthIndex = "codex", "slot-"+strconv.Itoa(i)
				row.Email, row.IdentityVersion = "sample"+strconv.Itoa(i)+"@example.test", "fixture-"+strconv.Itoa(i)
				row.Models = []string{"gpt-6.3-astra", "gpt-6.2-astra", "fixture-text"}
				if mode == "high-entropy" {
					row.Models[2] = "fixture-" + strconv.Itoa(i)
				}
				row.Reasoning = map[string]*thinkingOptions{
					"gpt-6.3-astra": {Levels: []string{"low", "medium", "high", "xhigh", "max"}, Modes: []string{"persistent"}},
					"gpt-6.2-astra": {Levels: []string{"low", "medium", "high", "xhigh", "max"}}, "fixture-text": nil,
				}
			}
			var wire, calls int
			var basis string
			read := func() {
				now = now.Add(3 * time.Second)
				token := ""
				for offset := 0; offset < 2000; offset += 100 {
					q := url.Values{"limit": {"100"}, "offset": {strconv.Itoa(offset)}}
					switch {
					case token != "":
						q.Set("snapshot", token)
					case mode != "legacy":
						q.Set("view", directoryFormat)
						if strings.HasPrefix(mode, "fresh-") && basis != "" {
							q.Set("basis", basis)
							q.Set("ordinal", "1999")
							q.Set("fresh", "1")
						}
					}
					reply := en.Handle(b.Context(), pluginapi.ManagementRequest{Method: "GET", Path: "/targets", Query: q})
					var header struct {
						Total    int    `json:"total"`
						Token    string `json:"snapshot"`
						View     string `json:"view"`
						SameAs   string `json:"same_as"`
						Position int    `json:"ordinal"`
					}
					if reply.StatusCode != 200 || json.Unmarshal(reply.Body, &header) != nil || header.Token == "" || header.Total != 2000 ||
						token != "" && header.Token != token {
						b.Fatal("incomplete inventory")
					}
					wire += len(reply.Body)
					calls++
					token = header.Token
					if header.View == directoryFormat {
						if mode == "legacy" || mode == "high-entropy" ||
							mode == "fresh-unchanged" && basis != "" && (header.SameAs != basis || header.Position != 1999) ||
							mode != "fresh-unchanged" && header.SameAs != "" {
							b.Fatal("unexpected catalog representation")
						}
						basis = token
						return
					}
				}
				if mode != "legacy" && mode != "high-entropy" {
					b.Fatal("unexpected fallback")
				}
			}
			read()
			wire, calls = 0, 0
			h.reads.Store(0)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if mode == "fresh-changed" {
					h.targets[0].IdentityVersion = "replacement-" + strconv.Itoa(i)
				}
				read()
			}
			b.StopTimer()
			if int(h.reads.Load()) != b.N {
				b.Fatal("each full directory must read the host exactly once")
			}
			b.ReportMetric(float64(wire)/float64(b.N), "response_B/op")
			b.ReportMetric(float64(calls)/float64(b.N), "requests/op")
			b.ReportMetric(1, "inventory_reads/op")
		})
	}
}
