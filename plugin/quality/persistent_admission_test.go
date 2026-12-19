package quality

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestPersistentChecksCatalogBeforeSubmissionAndEachSample(t *testing.T) {
	var advertised atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v8/management/routing/model-definitions/codex" {
			http.NotFound(w, r)
			return
		}
		if advertised.Load() {
			_, _ = io.WriteString(w, `{"channel":"codex","models":[{"id":"gpt-6.3-astra","thinking":{"levels":["high","max"],"modes":["ultra","persistent","private-unknown"]}}]}`)
		} else {
			_, _ = io.WriteString(w, `{"channel":"codex","models":[{"id":"gpt-6.3-astra","thinking":{"levels":["high","max","persistent"]}}]}`)
		}
	}))
	defer server.Close()
	client, err := NewManagementClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.authorize(http.Header{"Authorization": {"Bearer offline"}})
	calls := 0
	host := &NativeHost{Management: client, Call: func(method string, in, out any) error {
		switch method {
		case "host.auth.list":
			return decode([]byte(`{"files":[{"id":"fixture.json","auth_index":"fixture-idx","provider":"codex","status":"active","source":"file","account_type":"oauth"}]}`), out)
		case "host.auth.models":
			out.(*pluginapi.HostAuthModelsResponse).Credentials = []pluginapi.HostAuthModels{{
				ID: "fixture.json", AuthIndex: "fixture-idx", Provider: "codex", Models: []string{persistentModel},
			}}
		case "host.model.execute":
			req := in.(pluginapi.HostModelExecutionRequest)
			if req.EntryProtocol != "openai-response" || req.AuthID != "fixture.json" ||
				ojson.GetBytes(req.Body, "reasoning.effort").String() != "disabled" {
				t.Fatal("Persistent lost its binding or wire format")
			}
			calls++
			advertised.Store(false)
			*out.(*pluginapi.HostModelExecutionResponse) = pluginapi.HostModelExecutionResponse{
				StatusCode: 200, Body: []byte(`{"model":"gpt-6.3-astra","choices":[{"message":{"content":"4"},"finish_reason":"stop"}]}`),
			}
		default:
			t.Fatal("unexpected callback", method)
		}
		return nil
	}}
	en, _, _ := semanticsEngine(t)
	attachResponseFile(t, host, "fixture.json", "fixture-idx")
	en.host = host
	c := RunConfig{AuthID: "fixture.json", Provider: "codex", Models: []string{persistentModel},
		ExpectedObjectType: objectOAuth, ExpectedAuthIndex: "fixture-idx", QuestionID: "logic-boxes",
		Samples: 2, Parameters: Parameters{ReasoningEffort: persistentEffort}}
	if _, err := en.Submit(t.Context(), c); err == nil || !strings.Contains(err.Error(), "Persistent") || len(en.queue) != 0 {
		t.Fatal("a level alone must not authorize Persistent", err)
	}
	advertised.Store(true)
	page, err := en.readDisplayDirectory(t.Context())
	if err != nil || len(page.items) != 1 {
		t.Fatal("missing display target", err)
	}
	if got := string(displayedReasoning(t, page.items[0])[persistentModel]); got != `{"levels":["high","max"],"modes":["persistent"]}` {
		t.Fatal("unexpected mode projection", got)
	}
	run, err := en.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	en.executeTask(en.nextRunnableLocked())
	stored, err := en.Run(run.ID)
	if err != nil || calls != 1 || len(stored.Samples) != 1 || stored.Samples[0].Output != "4" ||
		stored.Config.Parameters.ReasoningEffort != persistentEffort || stored.Status == "completed" {
		t.Fatal("mode loss must stop the next sample without changing frozen evidence", calls, stored, err)
	}
}

func TestPersistentRejectsOtherModelsAndProtocols(t *testing.T) {
	en, _, _ := semanticsEngine(t)
	for _, tc := range []struct{ provider, model, effort, judge string }{
		{"codex", "gpt-6.2-sol", persistentEffort, "manual"},
		{"codex", persistentModel + "(disabled)", persistentEffort, "manual"},
		{"openai", persistentModel, persistentEffort, "manual"},
		{"codex", persistentModel, "disabled", "manual"},
		{"codex", persistentModel, persistentEffort, "deterministic"},
	} {
		c := RunConfig{AuthID: "fixture", Provider: tc.provider, Models: []string{tc.model},
			Parameters: Parameters{ReasoningEffort: tc.effort}, Judge: Judge{Mode: tc.judge}}
		if err := en.validateManual(&c); err == nil {
			t.Error("unexpected admission", tc)
		}
	}
}

func TestPersistentConfiguredModelCapabilities(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"channel":"codex","models":[{"id":"gpt-6.3-astra","thinking":{"levels":["high","max"],"modes":["persistent"]}}]}`)
	}))
	defer server.Close()
	client, err := NewManagementClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.authorize(http.Header{"Authorization": {"Bearer offline"}})
	route := func(wire string, thinking any) Target {
		model := providerObject{"name": wire, "alias": persistentModel, "thinking": thinking}
		return reasoningFixtureTarget("codex", "fixture", "", []any{model}, []string{persistentModel})
	}
	explicit := providerObject{"levels": []any{"low"}, "modes": []any{" Persistent ", "ultra", "private-mode"}}
	targets := []Target{
		route(persistentModel, explicit),
		route(persistentModel, providerObject{"levels": []any{"low"}}),
		route("other", explicit),
		route(persistentModel+"(high)", nil),
		route(persistentModel, nil),
	}
	client.addModelReasoning(t.Context(), targets)
	for i, want := range []string{
		`{"levels":["low"],"modes":["persistent"]}`,
		`{"levels":["low"]}`,
		`{"levels":["low"]}`,
		`{"levels":["high","max"]}`,
		`{"levels":["high","max"],"modes":["persistent"]}`,
	} {
		if got := string(displayedReasoning(t, targets[i])[persistentModel]); got != want {
			t.Errorf("route %d: got %s, want %s", i, got, want)
		}
	}
}

func TestPersistentDisabledDefaultRoute(t *testing.T) {
	f := newConfigAdapterFixture(t)
	group := f.groups["codex"][0]
	delete(group, "models")
	key := configList(group["keys"])[1]
	key["excluded-models"] = []any{"*"}
	route := f.selectedCodex("single-key-two")
	transport := f.host.Management.client.Transport
	f.host.Management.client.Transport = connectionTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v8/management/routing/model-definitions/codex" {
			const catalog = `{"channel":"codex","models":[{"id":"gpt-6.3-astra","thinking":{"levels":["high"],"modes":["persistent"]}},{"id":"other"}]}`
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(catalog))}, nil
		}
		return transport.RoundTrip(req)
	})
	en, _, _ := semanticsEngine(t)
	en.host = f.host
	page, err := en.readDisplayDirectory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(page.items, func(target Target) bool { return target.AuthID == route.id })
	if idx < 0 {
		t.Fatal("missing disabled route")
	}
	target := page.items[idx]
	if target.EffectiveAvailable || len(target.Models) != 0 || !target.ManualProbeAvailable || !contains(target.ManualProbeModels, persistentModel) ||
		string(displayedReasoning(t, target)[persistentModel]) != `{"levels":["high"],"modes":["persistent"]}` {
		t.Fatal("expected Persistent in the manual directory only", target)
	}
	c := RunConfig{AuthID: route.id, Provider: "codex", ExpectedObjectType: objectProvider, ExpectedAuthIndex: route.index,
		Models: []string{persistentModel}, QuestionID: "logic-boxes", Parameters: Parameters{ReasoningEffort: persistentEffort, MaxTokens: 4096}}
	run, err := en.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	en.executeTask(en.nextRunnableLocked())
	stored, err := en.Run(run.ID)
	if err != nil || stored.Status != "completed" || stored.Config.ManagedProbe == nil || !stored.Config.ManagedProbe.Disabled {
		t.Fatal("disabled probe did not complete with its original binding", stored, err)
	}
	key["excluded-models"] = []any{"*", "gpt-6.3-*"}
	if _, err := en.Submit(t.Context(), c); err == nil {
		t.Fatal("a mode cannot bypass a model exclusion")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.writes != 0 || f.attempts != 0 || f.calls != 1 || f.lastKey != "single-key-two" {
		t.Fatal("unexpected credential change or execution count")
	}
	checkPersistentProbeBody(t, f.lastRequest)
}
