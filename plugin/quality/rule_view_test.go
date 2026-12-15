package quality

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func readViewEngine(t testing.TB, n int) *Engine {
	t.Helper()
	c := DefaultConfig()
	c.DataDir, c.SchedulingEnabled = t.TempDir(), true
	store, err := OpenStore(c.DataDir, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	en := &Engine{cfg: c, store: store, now: time.Now, rules: map[string]*Rule{}, managed: map[string]*CredentialDisposition{}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("bench-rule-%04d", i)
		c := RunConfig{AuthID: fmt.Sprintf("bench-target-%d", i%4), Provider: "codex", Models: []string{"gpt-6.3-astra"}, QuestionID: "logic-candy", Samples: 1, Parameters: Parameters{MaxTokens: 512}, Judge: Judge{Mode: "deterministic"}}
		en.rules[id] = &Rule{ID: id, Name: fmt.Sprintf("Fixture %04d", i), Revision: 1, RunConfig: c, Enabled: true, SchedulingEnabled: true, Action: "observe_only", TargetScope: "single", TargetAuthIndex: fmt.Sprintf("slot-%d", i%4), TargetObjectType: "oauth", ObjectTypes: []string{"oauth"}, Status: "detecting", Cron: defaultRuleCron, NextRun: time.Date(2032, 1, 1, 0, 0, 0, 0, time.UTC)}
	}
	return en
}

type testRulePacket struct {
	View     string     `json:"view"`
	Snapshot string     `json:"snapshot"`
	SameAs   string     `json:"same_as"`
	Offset   int        `json:"offset"`
	Total    int        `json:"total"`
	Size     int        `json:"size"`
	Digest   string     `json:"digest"`
	Part     string     `json:"part"`
	Items    []ruleView `json:"items"`
	Orphans  int        `json:"orphaned_count"`
}
type testRuleContent struct {
	Items   []ruleView        `json:"items"`
	Orphans []HandlingSummary `json:"orphaned_handling"`
}

func ruleRequest(ctx context.Context, en *Engine, q url.Values) pluginapi.ManagementResponse {
	return en.Handle(ctx, pluginapi.ManagementRequest{Method: "GET", Path: "/rules", Query: q})
}

func ruleRead(t testing.TB, en *Engine, view bool, basis string, afterFirst func()) (testRulePacket, testRuleContent, int, int) {
	t.Helper()
	var first testRulePacket
	var result testRuleContent
	var raw strings.Builder
	bytes, calls := 0, 0
	for {
		offset := len(result.Items)
		if first.View != "" {
			offset = raw.Len()
		}
		q := url.Values{"limit": {"100"}, "offset": {strconv.Itoa(offset)}}
		if view {
			q.Set("view", "rules-v1")
			if calls > 0 && first.Snapshot != "" {
				q.Set("snapshot", first.Snapshot)
			}
			if calls == 0 && basis != "" {
				q.Set("basis", basis)
			}
		}
		response := ruleRequest(t.Context(), en, q)
		calls++
		bytes += len(response.Body)
		var p testRulePacket
		if response.StatusCode != 200 || response.Headers.Get("Cache-Control") != "no-store" || json.Unmarshal(response.Body, &p) != nil || p.Offset != offset || calls > 200 {
			t.Fatalf("invalid rules read: HTTP %d offset %d, call %d", response.StatusCode, p.Offset, calls)
		}
		if calls == 1 {
			first = p
			if afterFirst != nil {
				afterFirst()
			}
		}
		if p.View == "" {
			if len(p.Items) > 100 || len(p.Items) == 0 && offset < p.Total {
				t.Fatal("bad legacy page")
			}
			result.Items = append(result.Items, p.Items...)
			if len(result.Items) == p.Total {
				break
			}
			continue
		}
		if p.View != "rules-v1" || p.Digest == "" || p.Snapshot == "" || p.Digest != first.Digest || p.Snapshot != first.Snapshot || p.Total != first.Total || p.Size != first.Size || p.Orphans != first.Orphans {
			t.Fatal("inconsistent snapshot")
		}
		if p.SameAs != "" {
			if calls != 1 || p.SameAs != basis || p.Snapshot == basis || p.Part != "" {
				t.Fatal("bad validation reply")
			}
			break
		}
		if len(p.Part) == 0 || raw.Len()+len(p.Part) > p.Size {
			t.Fatal("invalid part")
		}
		raw.WriteString(p.Part)
		if raw.Len() == p.Size {
			if fmt.Sprintf("%x", sha256.Sum256([]byte(raw.String()))) != p.Digest || json.Unmarshal([]byte(raw.String()), &result) != nil ||
				len(result.Items) != p.Total || len(result.Orphans) != p.Orphans {
				t.Fatal("bad body")
			}
			break
		}
	}
	return first, result, calls, bytes
}

func TestRuleReadInterleaved(t *testing.T) {
	for _, view := range []bool{false, true} {
		for _, state := range []string{"on", "transition", "off"} {
			t.Run(fmt.Sprintf("%v/%s", view, state), func(t *testing.T) {
				en := readViewEngine(t, 1000)
				toggle := func() {
					if err := en.setScheduling(true, false); err != nil {
						t.Fatal(err)
					}
				}
				if state == "off" {
					toggle()
				}
				first, doc, calls, size := ruleRead(t, en, view, "", func() {
					if state == "transition" {
						toggle()
					}
				})
				on := 0
				for i, r := range doc.Items {
					if r.ID != fmt.Sprintf("bench-rule-%04d", i) || r.Revision != 1 {
						t.Fatal("order or identity changed")
					}
					if r.TimerActive {
						on++
					}
				}
				t.Logf("rules=%d active=%d responses=%d bytes=%d", len(doc.Items), on, calls, size)
				if len(doc.Items) != 1000 {
					t.Fatal("missing rows")
				}
				want := 1000
				if state == "off" {
					want = 0
				} else if state == "transition" && !view {
					want = 100
				}
				if on != want {
					t.Fatalf("mixed scheduling authority: %d active, want %d", on, want)
				}
				if view {
					if first.View != "rules-v1" || calls != 1 {
						t.Fatal("negotiation ignored")
					}
					next, current, n, b := ruleRead(t, en, true, first.Snapshot, nil)
					if state == "transition" {
						if next.SameAs != "" || len(current.Items) != 1000 {
							t.Fatal("stale authority")
						}
						for _, r := range current.Items {
							if r.TimerActive {
								t.Fatal("timer still enabled")
							}
						}
					} else if next.SameAs != first.Snapshot || n != 1 || b >= size/100 {
						t.Fatal("unchanged read not verified")
					}
				}
			})
		}
	}
}

func TestRuleReadFrozenMembersAndDispositions(t *testing.T) {
	en := readViewEngine(t, 1000)
	for _, r := range en.rules {
		r.ReviewStandard = strings.Repeat("多字节🌏", 150)
	}
	en.managed["slot"] = &CredentialDisposition{AuthID: "slot", ActionID: "act", RuleID: "bench-rule-0999", State: "attention"}
	en.managed["gone"] = &CredentialDisposition{AuthID: "gone", ActionID: "orphan", RuleID: "removed", State: "attention"}
	first, doc, n, _ := ruleRead(t, en, true, "", func() {
		en.mu.Lock()
		defer en.mu.Unlock()
		delete(en.rules, "bench-rule-0100")
		next := cloneRule(en.rules["bench-rule-0000"])
		next.ID = "zzz"
		en.rules[next.ID] = next
		r := en.rules["bench-rule-0999"]
		r.Name = "updated"
		r.Models[0] = "changed"
		r.DeletionCommandID = "deleting"
		en.managed["slot"].State = "restored"
		delete(en.managed, "gone")
		en.loginHolds = map[string]*credentialLoginHold{"bench-target-0": {State: "preparing"}}
		en.rules["bench-rule-0998"].Action = "pause_credential"
		en.rules["bench-rule-0998"].ActionID = "retained"
	})
	if n < 2 || first.View == "" || len(doc.Items) != 1000 || len(doc.Orphans) != 1 || doc.Items[100].ID != "bench-rule-0100" {
		t.Fatal("snapshot mixed after delete/insert")
	}
	last := doc.Items[999]
	if len(last.Handling) != 1 || last.Handling[0].State != "attention" || last.Name != "Fixture 0999" || last.Models[0] != "gpt-6.3-astra" || last.Status != "detecting" {
		t.Fatal("mutable display state escaped")
	}
	fresh, now, _, _ := ruleRead(t, en, true, first.Snapshot, nil)
	if fresh.SameAs != "" || len(now.Orphans) != 0 || now.Items[999].ID != "zzz" || now.Items[998].Status != "deleting" || len(now.Items[998].Handling) != 0 || now.Items[997].ActionID != "retained" || now.Items[997].Status != "unsupported" || now.Items[0].Status != "credential_update_pending" {
		t.Fatal("refresh lost a display dependency")
	}
}

func TestRuleReadContractLimits(t *testing.T) {
	en := readViewEngine(t, 1)
	now := time.Now()
	en.now = func() time.Time { return now }
	first := func(basis string) testRulePacket {
		q := url.Values{"view": {ruleViewVersion}, "offset": {"0"}, "limit": {"100"}}
		if basis != "" {
			q.Set("basis", basis)
		}
		resp := ruleRequest(t.Context(), en, q)
		var p testRulePacket
		if resp.StatusCode != 200 || json.Unmarshal(resp.Body, &p) != nil || p.Snapshot == "" {
			t.Fatal(resp.StatusCode)
		}
		return p
	}
	continuation := func(token string, offset int) int {
		return ruleRequest(t.Context(), en, url.Values{"view": {ruleViewVersion}, "limit": {"100"}, "offset": {strconv.Itoa(offset)}, "snapshot": {token}}).StatusCode
	}
	for _, x := range []string{"view=rules-v1&limit=100&offset=-2", "view=rules-v1&limit=101&offset=0",
		"view=rules-v1&limit=100&offset=01", "view=rules-v1&limit=100&offset=0&offset=0",
		"view=rules-v1&limit=100&offset=10", "view=rules-v1&limit=100&offset=0&basis=a",
		"view=rules-v1&limit=100&offset=0&bogus=1", "view=rules-v1&limit=100&offset=0&snapshot=" + ID()} {
		q, _ := url.ParseQuery(x)
		if ruleRequest(t.Context(), en, q).StatusCode != 400 {
			t.Fatal("accepted invalid parameter shape")
		}
	}
	a := first("")
	if first(a.Snapshot).SameAs != a.Snapshot {
		t.Fatal("validation miss")
	}
	if s := en.ruleViews.lookup(a.Snapshot, now); s == nil || len(s.body) > 0 {
		t.Fatal("cached an unnecessary public document")
	}
	r := en.rules["bench-rule-0000"]
	en.cfg.IncludeProviderTargets = true
	b := first(a.Snapshot)
	if b.SameAs != "" || a.Digest != b.Digest {
		t.Fatal("basis crossed authority")
	}
	r.Prompt = strings.Repeat("a", rulePartBytes+500)
	big := first("")
	if len(big.Part) != rulePartBytes || continuation(big.Snapshot, rulePartBytes) != 200 || continuation(big.Snapshot, 1) != 400 {
		t.Fatal("bad segment cut")
	}
	now = now.Add(ruleViewTTL)
	if continuation(big.Snapshot, rulePartBytes) != 409 || first(big.Snapshot).SameAs != "" {
		t.Fatal("expired")
	}
	r.Prompt = ""
	for range ruleViewSlots + 2 {
		first("")
	}
	if len(en.ruleViews.recent) > ruleViewSlots || en.ruleViews.lookup(big.Snapshot, now) != nil {
		t.Fatal("unbounded")
	}
	q := url.Values{"view": {ruleViewVersion}, "offset": {"0"}, "limit": {"100"}}
	en.ruleViews.capturing.Store(ruleCaptures)
	if ruleRequest(t.Context(), en, q).StatusCode != 503 {
		t.Fatal("capture overload")
	}
	en.ruleViews.capturing.Store(0)
	en.ruleViews.reading.Store(ruleReaders)
	if ruleRequest(t.Context(), en, q).StatusCode != 503 {
		t.Fatal("reader overload")
	}
	en.ruleViews.reading.Store(0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if ruleRequest(ctx, en, q).StatusCode == 200 {
		t.Fatal("read after cancellation")
	}
	if en.ruleViews.capturing.Load() != 0 || en.ruleViews.reading.Load() != 0 {
		t.Fatal("read leak")
	}
}

func TestRuleReadAuthoritativeDependencies(t *testing.T) {
	en := readViewEngine(t, 2)
	f := newConfigAdapterFixture(t)
	en.host = f.host
	m := f.host.Management
	change := func() { m.mu.Lock(); m.status.Revision++; m.mu.Unlock() }
	r := en.rules["bench-rule-0000"]
	r.Prompt = strings.Repeat("字", rulePartBytes/2)
	frozen, _, _, _ := ruleRead(t, en, true, "", nil)
	change()
	q := url.Values{"view": {ruleViewVersion}, "offset": {strconv.Itoa(len(frozen.Part))}, "limit": {"100"}, "snapshot": {frozen.Snapshot}}
	if ruleRequest(t.Context(), en, q).StatusCode != 409 {
		t.Fatal("stale continuation")
	}
	current, _, _, _ := ruleRead(t, en, true, frozen.Snapshot, nil)
	if current.SameAs != "" {
		t.Fatal("basis survived connection change")
	}
	r.Prompt = ""
	last, _, _, _ := ruleRead(t, en, true, "", nil)
	for _, mutate := range []func(){
		func() {
			en.scheduleRetry = map[string]scheduleRetry{r.ID: {revision: 1, due: r.NextRun, after: r.NextRun.Add(time.Second), reason: "busy"}}
		},
		func() {
			en.managed["x"] = &CredentialDisposition{RuleID: r.ID, ActionID: "id", AuthID: "x", State: "attention"}
		},
		func() { en.busyAuth = map[string]struct{}{"x": {}} },
		func() { en.managed["x"].RuleID = "orphan" },
		func() { r.ObjectTypes = []string{"provider"} },
		func() { r.ActionID = "retained" },
		func() { r.DeletionCommandID = "pending" },
	} {
		mutate()
		next, _, _, _ := ruleRead(t, en, true, last.Snapshot, nil)
		if next.SameAs != "" || next.Digest == last.Digest {
			t.Fatal("ignored a projection dependency")
		}
		last = next
	}
}

func TestRuleReadRace(t *testing.T) {
	en := readViewEngine(t, 1000)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			en.mu.Lock()
			en.cfg.SchedulingEnabled = i%2 == 0
			for _, r := range en.rules {
				r.Models[0] = strconv.Itoa(i)
			}
			en.mu.Unlock()
		}
	}()
	for range 5 {
		_, doc, _, _ := ruleRead(t, en, true, "", nil)
		for _, r := range doc.Items {
			if doc.Items[0].TimerActive != r.TimerActive || doc.Items[0].Models[0] != r.Models[0] {
				t.Fatal("partial revision")
			}
		}
	}
	<-done
}

func TestRuleReadSharedImmutableSegments(t *testing.T) {
	en := readViewEngine(t, 1000)
	now := time.Now()
	en.now = func() time.Time { return now }
	for _, r := range en.rules {
		r.ReviewStandard = strings.Repeat("目录", 200)
	}
	read := func() *ruleSnapshot {
		t.Helper()
		p, rows, n, _ := ruleRead(t, en, true, "", nil)
		s := en.ruleViews.lookup(p.Snapshot, now)
		if n < 2 || s == nil || len(s.body) != p.Size || len(rows.Items) != 1000 || p.SameAs != "" {
			t.Fatal("full independent view required")
		}
		return s
	}
	a := read()
	now = now.Add(time.Second)
	b := read()
	if a.id == b.id || a.created == b.created || a.digest != b.digest || &a.body[0] != &b.body[0] {
		t.Fatal("identical independent views duplicated their immutable document or reused a token")
	}
	en.rules["bench-rule-0999"].Name = "Updated 0999"
	c := read()
	if c.digest == b.digest || &b.body[0] == &c.body[0] || strings.Contains(string(b.body), "Updated 0999") {
		t.Fatal("changed data reused the original document")
	}
	en.rules["bench-rule-0999"].Name = "Fixture 0999"
	en.scheduleGeneration++
	d := read()
	if d.digest != b.digest || &d.body[0] == &b.body[0] {
		t.Fatal("reuse crossed a policy generation")
	}
	e := read()
	if &d.body[0] != &e.body[0] {
		t.Fatal("same-generation repeat failed to share")
	}
	now = now.Add(ruleViewTTL)
	f := read()
	if en.ruleViews.lookup(e.id, now) != nil || &e.body[0] == &f.body[0] {
		t.Fatal("expired view reused")
	}
}

func TestRuleViewEncodingEquivalence(t *testing.T) {
	for _, n := range []int{0, 1, 63, 64, 65, 128, 129} {
		doc := ruleDocument{Items: make([]*ruleView, 0, n), Orphans: make([]HandlingSummary, 0, n)}
		for i := range n {
			d := fmt.Sprintf("row-%04d", i)
			r := &ruleView{Rule: Rule{ID: d, Name: "A \"test\" 多字节 🌏 <item>\n"}}
			doc.Items = append(doc.Items, r)
			doc.Orphans = append(doc.Orphans, HandlingSummary{AuthID: d, ActionID: "test", State: "attention"})
		}
		full, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := doc.encode(t.Context())
		if err != nil || string(full) != string(encoded) {
			t.Fatalf("document differs at %d rows: %v", n, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := doc.encode(ctx); err != context.Canceled {
			t.Fatalf("cancellation at %d rows: %v", n, err)
		}
	}
	enc := ruleEncoding{size: ruleViewBytes - 2}
	if enc.add([]byte("]}")) != nil || enc.add([]byte(" ")) != errRuleViewBusy || enc.size != ruleViewBytes {
		t.Fatal("document length boundary was not enforced")
	}
}
