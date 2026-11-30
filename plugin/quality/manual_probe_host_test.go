package quality

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// The fake management endpoint expands only the placeholder, verifies the
// single pinned index and forwards exclusively to this test's own upstream.
type manualWireFixture struct {
	host                          *NativeHost
	target                        Target
	entry                         pluginapi.HostAuthFileEntry
	file                          map[string]any
	registered                    []string
	aliases                       map[string][]map[string]string
	upstream                      string
	mu                            sync.Mutex
	calls, writes, staticReads    int
	last                          map[string]any
	headers                       http.Header
	answer, responseModel, finish string
	afterRequest                  func()
}

func newManualWireFixture(t *testing.T, provider string) *manualWireFixture {
	t.Helper()
	f := &manualWireFixture{
		file:       map[string]any{"type": provider, "disabled": true, "access_token": "test-access-token", "account_id": "test-account-id", "device_id": "test-device-id"},
		entry:      pluginapi.HostAuthFileEntry{ID: "file", AuthIndex: "test-index", Name: "file.json", Type: provider, Provider: provider, AccountType: "oauth", Source: "file", Status: "disabled", Disabled: true},
		registered: []string{}, answer: "correct", finish: "stop",
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer test-access-token" || r.Header.Get("X-Management-Key") != "" {
			t.Error("incorrect upstream identity")
		}
		if err := json.NewDecoder(r.Body).Decode(&f.last); err != nil {
			t.Error(err)
			return
		}
		f.headers = r.Header.Clone()
		f.calls++
		if f.afterRequest != nil {
			f.afterRequest()
		}
		model, _ := f.last["model"].(string)
		if f.responseModel != "" {
			model = f.responseModel
		}
		if strings.HasSuffix(r.URL.Path, "/responses") {
			state, event := "completed", "response.completed"
			data := map[string]any{"model": model}
			if f.finish == "length" {
				state, event = "incomplete", "response.incomplete"
				data["incomplete_details"] = map[string]any{"reason": "max_output_tokens"}
			}
			data["status"] = state
			data["output"] = []any{map[string]any{"type": "message", "status": state, "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": f.answer}}}}
			raw, _ := json.Marshal(map[string]any{"type": event, "response": data})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", raw)
		} else {
			if r.URL.Path != "/v1/chat/completions" {
				t.Errorf("unexpected chat endpoint %s", r.URL.Path)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"model": model, "choices": []any{map[string]any{"index": 0, "message": map[string]string{"role": "assistant", "content": f.answer}, "finish_reason": f.finish}}})
		}
	}))
	t.Cleanup(up.Close)
	f.upstream = up.URL
	f.entry.BaseURL = up.URL + "/v1"
	management := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-management-only" {
			t.Error("invalid management identity")
			w.WriteHeader(401)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET " + readinessPath:
			fmt.Fprint(w, `{"in_flight":0}`)
		case "GET /v8/management/config/requests/proxy-url":
			fmt.Fprint(w, `"direct"`)
		case "GET /v8/management/config/oauth/model-alias":
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.aliases == nil {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":"not_found"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(f.aliases)
		case "GET /v8/management/routing/model-definitions/codex":
			f.mu.Lock()
			f.staticReads++
			f.mu.Unlock()
			fmt.Fprint(w, `{"channel":"codex","models":[{"id":"wire"},{"id":"excluded-1"}]}`)
		case "POST /v8/management/requests/api-call":
			var in struct {
				Index             string `json:"auth_index"`
				Method, URL, Data string
				Header            map[string]string
				Proxy             string `json:"proxy_url"`
			}
			if json.NewDecoder(r.Body).Decode(&in) != nil || in.Method != "POST" || in.Index != "test-index" || in.Header["Authorization"] != "Bearer $TOKEN$" ||
				in.Proxy != "direct" || in.URL != up.URL+"/v1/responses" && in.URL != up.URL+"/v1/chat/completions" || strings.Contains(in.Data, "$TOKEN$") {
				t.Error("unsafe or incorrectly bound management request")
				w.WriteHeader(400)
				return
			}
			req, _ := http.NewRequestWithContext(r.Context(), "POST", in.URL, strings.NewReader(in.Data))
			for name, value := range in.Header {
				req.Header.Set(name, strings.ReplaceAll(value, "$TOKEN$", "test-access-token"))
			}
			response, err := up.Client().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			var body strings.Builder
			if _, err = io.Copy(&body, response.Body); err != nil {
				t.Error(err)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status_code": response.StatusCode, "body": body.String()})
		default:
			f.mu.Lock()
			f.writes++
			f.mu.Unlock()
			t.Errorf("unexpected management operation %s %s", r.Method, r.URL.Path)
			w.WriteHeader(405)
		}
	}))
	t.Cleanup(management.Close)
	client, err := NewManagementClient(management.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.authorize(http.Header{"Authorization": {"Bearer test-management-only"}})
	f.host = &NativeHost{Management: client, Call: func(method string, request, response any) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch method {
		case "host.auth.get_runtime":
			if request.(pluginapi.HostAuthGetRequest).AuthIndex != f.entry.AuthIndex {
				return fmt.Errorf("wrong SDK index")
			}
			response.(*pluginapi.HostAuthGetRuntimeResponse).Auth = f.entry
		case "host.auth.get":
			if request.(pluginapi.HostAuthGetRequest).AuthIndex != f.entry.AuthIndex {
				return fmt.Errorf("wrong file index")
			}
			raw, _ := json.Marshal(f.file)
			*response.(*pluginapi.HostAuthGetResponse) = pluginapi.HostAuthGetResponse{AuthIndex: f.entry.AuthIndex, Name: f.entry.Name, JSON: raw}
		case "host.auth.models":
			if request.(pluginapi.HostAuthModelsRequest).AuthIndex != f.entry.AuthIndex {
				return fmt.Errorf("wrong catalog index")
			}
			response.(*pluginapi.HostAuthModelsResponse).Credentials = []pluginapi.HostAuthModels{{ID: f.entry.ID, AuthIndex: f.entry.AuthIndex, Provider: f.entry.Provider, Models: f.registered}}
		default:
			return fmt.Errorf("unexpected callback %s", method)
		}
		return nil
	}}
	f.target = runtimeTarget(f.entry, pluginapi.HostAuthModels{}, true)
	return f
}

func (f *manualWireFixture) execute(t *testing.T, model string) Sample {
	t.Helper()
	target, snapshot := f.host.manualProbeTarget(t.Context(), f.target)
	if target.ManualProbeReason != "" || !snapshot.Disabled {
		t.Fatal("binding failed", target.ManualProbeReason)
	}
	return f.host.Execute(t.Context(), Execution{AuthID: target.AuthID, AuthIndex: target.AuthIndex, Provider: target.Provider, ObjectType: objectOAuth,
		Source: "manual_test", Model: model, Prompt: "question $TOKEN$", System: "system $TOKEN$", ManagedProbe: &snapshot, ResponseLimit: 262144, Parameters: Parameters{MaxTokens: 4096, ReasoningEffort: "high"}})
}

func TestManualDisabledFileWireProtocol(t *testing.T) {
	for _, tc := range []struct{ provider, model, wire string }{
		{"codex", "检测,manual-alias", "检测,manual-alias"}, {"openai-compatibility", "custom", "custom"},
		{"kimi", "kimi-k2", "k2"}, {"kimi-ai", "Kimi-K2.8-code", "kimi-for-coding"}, {"kimi.ai", "kimi-k3[1m](high)", "k3(high)"},
	} {
		t.Run(tc.provider+"/"+tc.model, func(t *testing.T) {
			f := newManualWireFixture(t, tc.provider)
			s := f.execute(t, tc.model)
			f.mu.Lock()
			defer f.mu.Unlock()
			if s.ExecutionStatus != "completed" || s.ResponseModel != tc.wire || s.Output != "correct" || f.calls != 1 || f.writes != 0 || f.file["disabled"] != true || f.last["model"] != tc.wire {
				t.Fatalf("status=%s result=%s error=%s calls=%d writes=%d", s.ExecutionStatus, s.ResponseModel, s.Error, f.calls, f.writes)
			}
			raw, _ := json.Marshal(f.last)
			if strings.Count(string(raw), "$TOKEN$") != 2 || strings.Contains(string(raw), "test-access-token") {
				t.Fatal("prompt/control placeholder expanded or output system lost")
			}
			if tc.provider == "codex" {
				if f.last["max_output_tokens"] != float64(4096) || f.headers.Get("Chatgpt-Account-Id") != "test-account-id" {
					t.Fatal("lost Codex budget or binding")
				}
			} else {
				if f.last["max_tokens"] != float64(4096) {
					t.Fatal("lost chat budget")
				}
				if strings.HasPrefix(tc.provider, "kimi") && (f.headers.Get("X-Msh-Device-Id") != "test-device-id" || f.last["thinking"].(map[string]any)["effort"] != "high") {
					t.Fatal("lost Kimi device or reasoning binding")
				}
			}
		})
	}
}

func TestManualDisabledWireAliasesAndOutput(t *testing.T) {
	for _, mode := range []string{"global alias", "file alias", "file wire", "exact raw", "secret echo", "wrong model", "changed endpoint", "changed aliases", "partial"} {
		t.Run(mode, func(t *testing.T) {
			f := newManualWireFixture(t, "codex")
			f.aliases = map[string][]map[string]string{"codex": {{"name": "global-wire", "alias": "public"}, {"name": "old-wire", "alias": "local"}}}
			f.file["models"] = []any{map[string]string{"name": "local-wire", "alias": "local"}}
			model, wire := "public", "global-wire"
			if mode == "file alias" {
				model, wire = "local", "local-wire"
			}
			if mode == "file wire" || mode == "exact raw" {
				model, wire = "local-wire", "local-wire"
				if mode == "exact raw" {
					model, wire = "other", "other"
				}
			}
			switch mode {
			case "secret echo":
				f.answer = "Authorization: Bearer test-access-token"
			case "wrong model":
				f.responseModel = "substitute"
			case "changed endpoint":
				f.afterRequest = func() { f.entry.BaseURL = f.upstream + "/changed" }
			case "changed aliases":
				f.afterRequest = func() { f.aliases["codex"][0]["name"] = "new-wire" }
			case "partial":
				f.finish = "length"
				f.answer = "<svg>partial"
			}
			got := f.execute(t, model)
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.last["model"] != wire || f.calls != 1 || f.writes != 0 {
				t.Fatal("incorrect call count, wire model or write")
			}
			switch mode {
			case "secret echo", "wrong model":
				if got.ExecutionStatus != "incomplete" || got.Output != "" {
					t.Fatal("unverified or sensitive output retained", got.ExecutionStatus)
				}
			case "changed endpoint", "changed aliases":
				if !got.Evidence.ConditionsChanged || got.Output != "" {
					t.Fatal("changed route produced evidence")
				}
			case "partial":
				if got.ExecutionStatus != "incomplete" || got.Output != f.answer || got.Reason != errResponseTokenLimit.Error() {
					t.Fatal("verified partial answer was lost", got.Error)
				}
			default:
				if got.ExecutionStatus != "completed" || got.ResponseModel != wire {
					t.Fatal("known map failed", got.Error)
				}
			}
		})
	}
}

func TestManualDisabledDirectorySharesDefaultModels(t *testing.T) {
	f := newManualWireFixture(t, "codex")
	targets := []Target{f.target}
	f.target.Provider = "meta"
	targets = append(targets, f.target)
	for i := 0; i < 5; i++ {
		targets = append(targets, Target{IsProvider: true, ObjectType: objectProvider, ManualDisabled: true, identityVerified: true, AuthID: "codex:apikey:012345abcdef", AuthIndex: "idx", Provider: "codex",
			manualDefaultModels: &providerDefaultModelFilter{prefix: "p", forcePrefix: true, excluded: []string{"excluded-*"}}})
	}
	f.host.manualProbeDirectoryTargets(t.Context(), targets)
	if targets[0].ManualProbeReason != "" || len(targets[0].ManualProbeModels) != 0 || targets[1].ManualProbeReason == "" {
		t.Fatal("wrong file directory support")
	}
	for _, item := range targets[2:] {
		if item.ManualProbeReason != "" || !slices.Equal(item.ManualProbeModels, []string{"p/wire"}) {
			t.Fatal("failed to apply disabled route's default filter")
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls != 0 || f.writes != 0 || f.staticReads != 1 {
		t.Fatal("directory triggered probes, mutation or repeated config reads", f.staticReads)
	}
}

func TestManualDisabledDefaultCodexRouteBindsExactKeyAndModel(t *testing.T) {
	f := newConfigAdapterFixture(t)
	group := f.groups["codex"][0]
	delete(group, "models")
	key := configList(group["keys"])[1]
	delete(key, "models")
	key["excluded-models"] = []any{"excluded-*", "*"}
	selected := f.selectedCodex("single-key-two")
	transport := f.host.Management.client.Transport
	f.host.Management.client.Transport = connectionTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/v8/management/routing/model-definitions/codex" {
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"channel":"codex","models":[{"id":"wire"},{"id":"excluded-model"}]}`))}, nil
		}
		return transport.RoundTrip(req)
	})
	targets, err := f.host.Targets(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	f.host.manualProbeDirectoryTargets(t.Context(), targets)
	i := slices.IndexFunc(targets, func(t Target) bool { return t.AuthID == selected.id })
	if i < 0 || !slices.Equal(targets[i].ManualProbeModels, []string{"wire"}) || targets[i].EffectiveAvailable {
		t.Fatal("missing read-only disabled model view")
	}
	target, snapshot := f.host.manualProbeTarget(t.Context(), targets[i])
	if !snapshot.Disabled || target.ManualProbeReason != "" {
		t.Fatal(target.ManualProbeReason)
	}
	e := Execution{ManagedProbe: &snapshot, Source: "manual_test", ObjectType: objectProvider, AuthID: selected.id, AuthIndex: selected.index, Provider: "codex", Model: "wire", Parameters: Parameters{MaxTokens: 4096}}
	valid := f.host.Execute(t.Context(), e)
	e.Model = "excluded-model"
	rejected := f.host.Execute(t.Context(), e)
	f.mu.Lock()
	defer f.mu.Unlock()
	if valid.ExecutionStatus != "completed" || valid.Output != "4" || rejected.ExecutionStatus != "skipped" || f.calls != 1 || f.writes != 0 || f.attempts != 0 || f.lastKey != "single-key-two" {
		t.Fatal("default Codex probe lost its pinned route/model or altered the configuration", valid.Error, rejected.Error)
	}
}

func TestManualDisabledFileUnsupportedTransportBlocksBeforeCall(t *testing.T) {
	for _, tc := range []struct {
		name, provider string
		change         func(*manualWireFixture)
	}{
		{"refresh can mutate", "xai", func(*manualWireFixture) {}},
		{"native project protocol", "antigravity", func(*manualWireFixture) {}},
		{"compatibility without configured origin", "openai-compatibility", func(f *manualWireFixture) { f.entry.BaseURL = "" }},
		{"Kimi without stored device", "kimi", func(f *manualWireFixture) { delete(f.file, "device_id") }},
		{"ID token is not an access token", "codex", func(f *manualWireFixture) { delete(f.file, "access_token"); f.file["id_token"] = "fake-id-token" }},
		{"invalid proxy", "codex", func(f *manualWireFixture) { f.file["proxy_url"] = "bad-proxy" }},
		{"unavailable runtime", "codex", func(f *manualWireFixture) { f.entry.Unavailable = true }},
		{"dynamic header", "codex", func(f *manualWireFixture) { f.file["headers"] = map[string]string{"X-Custom": "$TOKEN$"} }},
		{"ambiguous state", "codex", func(f *manualWireFixture) { f.file["disabled"] = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newManualWireFixture(t, tc.provider)
			tc.change(f)
			target, s := f.host.manualProbeTarget(t.Context(), f.target)
			if s.AuthID != "" || target.ManualProbeReason == "" || f.calls != 0 || f.writes != 0 {
				t.Fatal("unsupported file advertised a usable route", target.ManualProbeReason)
			}
		})
	}
}
