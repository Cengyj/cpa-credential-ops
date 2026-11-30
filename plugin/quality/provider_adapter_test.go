package quality

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// The fake config view exposes auth_index only while the compatible group
// is registered, exactly as the official v8 GET does.
type configAdapterFixture struct {
	t                                  *testing.T
	mu                                 sync.Mutex
	groups                             map[string][]providerObject
	writes, attempts, calls, redirects int
	reject, redirect, echo             bool
	lastRequest                        map[string]any
	lastKey, answer, responseBody      string
	afterRequest                       func()
	host                               *NativeHost
	base                               string
}

func newConfigAdapterFixture(t *testing.T) *configAdapterFixture {
	t.Helper()
	f := &configAdapterFixture{t: t}
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { f.mu.Lock(); defer f.mu.Unlock(); f.redirects++ }))
	t.Cleanup(trap.Close)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lastKey = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if r.URL.Path != "/v1/responses" || f.lastKey != "single-key-one" && f.lastKey != "single-key-two" || r.Header.Get("X-Management-Key") != "" {
			t.Error("probe did not use a configured Codex endpoint and key")
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["stream"] != true || body["store"] != false || body["input"] == nil || body["messages"] != nil {
			t.Error("invalid Codex Responses request")
		}
		f.lastRequest = body
		f.calls++
		if f.afterRequest != nil {
			f.afterRequest()
		}
		if f.redirect {
			http.Redirect(w, r, trap.URL, http.StatusTemporaryRedirect)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if f.responseBody != "" {
			_, _ = io.WriteString(w, f.responseBody)
			return
		}
		answer := f.answer
		if answer == "" {
			answer = "4"
		}
		if f.echo {
			answer = f.lastKey
		}
		terminal, _ := json.Marshal(map[string]any{"type": "response.completed", "response": map[string]any{
			"id": "fixture-response", "model": body["model"], "status": "completed",
			"output": []any{map[string]any{"type": "message", "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": answer}}}},
		}})
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", terminal)
	}))
	t.Cleanup(up.Close)
	f.base = up.URL + "/v1"
	f.groups = map[string][]providerObject{
		"openai-compatibility": {
			{"name": "Example", "base-url": f.base, "keys": []any{providerObject{"api-key": "example-provider-key-one", "proxy-url": "direct"}, providerObject{"api-key": "example-provider-key-two"}}, "models": []any{providerObject{"name": "wire", "alias": "alias"}}, "headers": providerObject{"X-Route": "private-marker"}, "priority": json.Number("9007199254740993")},
			{"name": "Other", "base-url": "https://offline.invalid/v1", "keys": []any{providerObject{"api-key": "other"}}},
		},
		"codex": {{"name": "Example", "base-url": f.base, "models": []any{providerObject{"name": "wire", "alias": "alias"}}, "excluded-models": []any{"legacy-*"}, "keys": []any{providerObject{"api-key": "single-key-one"}, providerObject{"api-key": "single-key-two", "excluded-models": []any{"other-*"}}}}},
	}
	mgmt := httptest.NewServer(http.HandlerFunc(f.serveConfig))
	t.Cleanup(mgmt.Close)
	client, err := NewManagementClient(mgmt.URL)
	if err != nil {
		t.Fatal(err)
	}
	client.authorize(http.Header{"Authorization": {"Bearer offline-panel"}})
	f.host = &NativeHost{Management: client, Call: func(method string, request, response any) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch method {
		case "host.auth.models":
			req := request.(pluginapi.HostAuthModelsRequest)
			out := response.(*pluginapi.HostAuthModelsResponse)
			out.Credentials = []pluginapi.HostAuthModels{}
			for _, r := range f.routes() {
				if req.AuthIndex != "" && r.index != req.AuthIndex || r.unit == "group" && r.disabled {
					continue
				}
				models := []string{"alias"}
				if r.disabled {
					models = []string{}
				}
				out.Credentials = append(out.Credentials, pluginapi.HostAuthModels{ID: r.id, AuthIndex: r.index, Provider: r.executor, Models: models})
			}
		case "host.auth.list":
			return decode([]byte(`{"files":[]}`), response)
		case "host.auth.get_runtime":
			return errors.New("not a file")
		default:
			t.Fatal("unexpected model or credential callback", method)
		}
		return nil
	}}
	return f
}

func (f *configAdapterFixture) routes() []providerRoute {
	var all []providerRoute
	for family, groups := range f.groups {
		for _, group := range groups {
			keys := configList(group["keys"])
			for _, k := range keys {
				r := providerRoute{family: family, name: configText(group["name"]), executor: family, base: configText(group["base-url"]), unit: "route", key: k, keys: keys, group: group}
				r.proxy = configText(r.effective("proxy-url"))
				r.prefix = strings.Trim(configText(r.effective("prefix")), "/")
				groupDisabled, _ := group["disabled"].(bool)
				r.disabled = groupDisabled || hasProviderWildcard(configStrings(r.effective("excluded-models")))
				if family == "openai-compatibility" {
					r.executor = compatibilityExecutor(r.name)
					r.unit = "group"
					r.disabled, _ = group["disabled"].(bool)
				}
				r.id, r.index = r.identity()
				all = append(all, r)
			}
		}
	}
	return all
}

func (f *configAdapterFixture) serveConfig(w http.ResponseWriter, req *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Header.Get("Authorization") != "Bearer offline-panel" {
		w.WriteHeader(401)
		return
	}
	tag := func() string { return `"` + fingerprint(f.groups) + `"` }
	if req.Method == "GET" {
		if req.URL.Path != providerConfigPath+"/codex" || len(f.groups["codex"]) == 0 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"not_found"}`)
			return
		}
		w.Header().Set("ETag", tag())
		// v8 decorates a view, leaving its underlying file unchanged.
		b, _ := json.Marshal(f.groups)
		var copy map[string][]providerObject
		dec := json.NewDecoder(strings.NewReader(string(b)))
		dec.UseNumber()
		_ = dec.Decode(&copy)
		for _, group := range f.routes() {
			if group.unit == "group" && group.disabled {
				continue
			}
			for _, g := range copy[group.family] {
				for _, k := range configList(g["keys"]) {
					if k["api-key"] == group.key["api-key"] {
						k["auth_index"] = group.index
					}
				}
			}
		}
		_ = json.NewEncoder(w).Encode(copy["codex"])
		return
	}
	family := strings.TrimPrefix(req.URL.Path, providerConfigPath+"/")
	if req.Method != "PUT" || f.groups[family] == nil {
		f.t.Error("unexpected config write", req.Method, req.URL.Path)
		w.WriteHeader(400)
		return
	}
	f.attempts++
	if f.reject || req.Header.Get("If-Match") != tag() {
		w.WriteHeader(412)
		return
	}
	var list []providerObject
	dec := json.NewDecoder(req.Body)
	dec.UseNumber()
	if err := dec.Decode(&list); err != nil {
		f.t.Fatal(err)
	}
	for _, g := range list {
		delete(g, "auth_index")
		for _, k := range configList(g["keys"]) {
			delete(k, "auth_index")
		}
	}
	f.groups[family] = list
	f.writes++
	w.Header().Set("ETag", tag())
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

func TestManualRegisteredProviderWithPersistedErrorSuspension(t *testing.T) {
	ctx := context.Background()
	f := newConfigAdapterFixture(t)
	en, _, _ := semanticsEngine(t)
	en.host = f.host
	group := f.groups["codex"][0]
	selected := f.selectedCodex("single-key-two")
	key := configList(group["keys"])[1]
	config := RunConfig{AuthID: selected.id, Provider: selected.executor, Models: []string{"alias"}, QuestionID: "logic-boxes", Judge: Judge{Mode: "manual"}}
	rule, err := en.SaveRule(ctx, Rule{Name: "observed", Enabled: true, ObjectTypes: []string{objectProvider}, RunConfig: config}, false)
	if err != nil {
		t.Fatal(err)
	}

	f.mu.Lock()
	key["excluded-models"] = []any{"other-*", "*"}
	f.mu.Unlock()
	snapshot, err := f.host.CredentialSnapshot(ctx, selected.id, selected.index)
	if err != nil || !snapshot.Disabled || snapshot.ProviderMechanism != "excluded_models" {
		t.Fatal("disabled fixture route did not return a bound Codex snapshot", err)
	}
	update := changes()
	update.dispositions = append(update.dispositions, &CredentialDisposition{
		AuthID: selected.id, RuleID: rule.ID, ActionID: "persisted-provider-error", Operation: disableCredential,
		State: "disabled", UpstreamCondition: "unauthorized", Snapshot: snapshot,
	})
	if err := en.commitLocked(update); err != nil {
		t.Fatal(err)
	}
	en.managed = nil
	if err := en.loadDispositions(); err != nil {
		t.Fatal(err)
	}
	old := en.managed[selected.id]
	disabled, err := en.Submit(ctx, config)
	if err != nil || !disabled.Config.manualDisabledProbe() {
		t.Fatal("confirmed disabled provider was not bound for one manual test", err)
	}
	en.executeTask(en.nextRunnableLocked())
	result, err := en.Run(disabled.ID)
	if err != nil || len(result.Samples) != 1 || result.Samples[0].Output != "4" || result.ActionStatus != "not_applicable" ||
		f.calls != 1 || f.writes != 0 || f.attempts != 0 || en.managed[selected.id] != old {
		t.Fatal("manual provider probe changed the disabled route or handling owner", err)
	}

	f.mu.Lock()
	key["excluded-models"] = []any{"other-*"}
	f.mu.Unlock()
	target, err := f.host.pinnedTarget(ctx, selected.id, selected.index)
	if err != nil || target.RuntimeStatus != "registered" || !target.IsProvider || !target.EffectiveAvailable {
		t.Fatal("catalog-only route was not verified after being re-enabled", err, target)
	}
	run, err := en.Submit(ctx, config)
	if err != nil || run.Config.SubjectIndex != selected.index || run.Config.ManualPolicyActionID != "" || run.Config.ManualAccountFingerprint == "" || run.Config.ManagedProbe != nil {
		t.Fatal("manual admission did not freeze the selected registered route and disposition", run, err)
	}
	en.executeTask(en.nextRunnableLocked())
	stored, err := en.Run(run.ID)
	if err != nil || stored.Status != "completed" || len(stored.Samples) != 1 || stored.Samples[0].Output != "4" ||
		f.calls != 2 || f.lastKey != "single-key-two" || f.lastRequest["model"] != "wire" || stored.Samples[0].Evidence.Path != providerConfigProbe {
		t.Fatal("manual test did not complete through the selected Codex configuration", stored, err, f.calls)
	}
	batch, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
	if err != nil || batch.Count != 1 || batch.Skipped != 0 || activeDisposition(en.managed[selected.id]) || en.managed[selected.id].ActionID != old.ActionID {
		t.Fatal("manual admission failed to retire stale group exclusion", batch, err)
	}

	pending, err := en.Submit(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	group["priority"] = json.Number("7")
	f.mu.Unlock()
	en.execute(pending.ID)
	updated, err := en.Run(pending.ID)
	if err != nil || updated.Status != "completed" || len(updated.Samples) != 1 || updated.Samples[0].Output != "4" ||
		f.lastKey != "single-key-two" || f.attempts != 0 || f.calls != 3 {
		t.Fatal("changing route priority invalidated a queued test of the same enabled key", updated, err)
	}
	current, err := en.Submit(ctx, config)
	if err != nil {
		t.Fatal("a new manual test could not bind the current enabled configuration", err)
	}
	en.execute(current.ID)
	fresh, err := en.Run(current.ID)
	if err != nil || fresh.Status != "completed" || f.attempts != 0 || f.calls != 4 {
		t.Fatal("current Codex configuration did not execute without management writes", fresh, err)
	}
}

func TestManualDisabledCodexGroupPinsOnlySelectedRoute(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en, _, _ := semanticsEngine(t)
	en.host = f.host
	group := f.groups["codex"][0]
	group["disabled"] = true
	route := f.selectedCodex("single-key-two")
	config := RunConfig{AuthID: route.id, Provider: route.executor, ExpectedAuthIndex: route.index, ExpectedObjectType: objectProvider,
		Models: []string{"alias"}, QuestionID: "logic-candy", Judge: Judge{Mode: "manual"}}
	run, err := en.Submit(t.Context(), config)
	if err != nil || !run.Config.manualDisabledProbe() {
		t.Fatal("could not admit a verified disabled group member", err)
	}
	en.execute(<-en.queue)
	got, err := en.Run(run.ID)
	if err != nil || got.Status != "completed" || len(got.Samples) != 1 || got.Samples[0].Output != "4" || f.lastKey != "single-key-two" ||
		f.calls != 1 || f.writes != 0 || f.attempts != 0 || group["disabled"] != true || len(en.managed) != 0 {
		t.Fatal("manual group test did not preserve both routes and use only the chosen key", err, got)
	}
}

func (f *configAdapterFixture) selectedCodex(key string) providerRoute {
	f.t.Helper()
	for _, route := range f.routes() {
		if route.family == "codex" && configText(route.key["api-key"]) == key {
			return route
		}
	}
	f.t.Fatal("missing fixture Codex route")
	return providerRoute{}
}

func (f *configAdapterFixture) codexSnapshot(key string) CredentialSnapshot {
	f.t.Helper()
	r := f.selectedCodex(key)
	s, err := f.host.CredentialSnapshot(f.t.Context(), r.id, r.index)
	if err != nil {
		f.t.Fatal("fixture snapshot failed", err)
	}
	return s
}

func TestCodexRouteDeletionPreservesSiblingsAndDropsEmptyGroups(t *testing.T) {
	f := newConfigAdapterFixture(t)
	ctx := t.Context()
	group := f.groups["codex"][0]
	keys := group["keys"].([]any)
	group["opaque"] = providerObject{"count": json.Number("9007199254740993"), "empty": nil}
	keys[0].(providerObject)["opaque"] = []any{false, json.Number("9007199254740995")}
	group["keys"] = append(keys, providerObject{"api-key": "synthetic-tail-key"})
	other := providerObject{"name": "sibling", "base-url": f.base, "models": group["models"], "keys": []any{providerObject{"api-key": "synthetic-sibling-key"}}}
	f.groups["codex"] = append(f.groups["codex"], other)
	unrelated, siblingConfig := fingerprint(f.groups["openai-compatibility"]), fingerprint(other)
	wantFirst := withoutProviderIndex(group)
	members := group["keys"].([]any)
	wantFirst["keys"] = []any{members[0], members[2]}
	remainingConfig := fingerprint(wantFirst)
	for i, key := range []string{"single-key-two", "synthetic-sibling-key", "single-key-one", "synthetic-tail-key"} {
		s := f.codexSnapshot(key)
		if absent, err := f.host.providerRouteAbsent(ctx, s); err != nil || absent {
			t.Fatal("existing route incorrectly confirmed absent", err)
		}
		if err := f.host.DeleteCredential(ctx, s); err != nil {
			t.Fatal("route removal failed", err)
		}
		if absent, err := f.host.providerRouteAbsent(ctx, s); err != nil || !absent {
			t.Fatal("deleted route could not be acknowledged", err)
		}
		if f.writes != i+1 || f.attempts != i+1 || f.calls != 0 || fingerprint(f.groups["openai-compatibility"]) != unrelated {
			t.Fatal("unexpected management write or upstream call")
		}
		switch groups := f.groups["codex"]; i {
		case 0:
			if len(groups) != 2 || fingerprint(groups[0]) != remainingConfig || fingerprint(groups[1]) != siblingConfig {
				t.Fatal("removing the middle key changed surviving keys, groups or opaque configuration")
			}
		case 1:
			if len(groups) != 1 || fingerprint(groups[0]) != remainingConfig {
				t.Fatal("removing the last key in a sibling group changed a retained group")
			}
		case 3:
			if groups == nil || len(groups) != 0 {
				t.Fatal("removing the last key did not submit an empty family array")
			}
		}
	}
}

func TestCodexRouteDeletionPreconditions(t *testing.T) {
	ctx := t.Context()
	f := newConfigAdapterFixture(t)
	s := f.codexSnapshot("single-key-two")
	malformed := s
	malformed.Fingerprint = "stale"
	if err := f.host.DeleteCredential(ctx, malformed); !errors.Is(err, errProviderPrecondition) || f.attempts != 0 {
		t.Fatal("stale route snapshot caused a write", err)
	}
	for _, invalid := range []func(*CredentialSnapshot){
		func(v *CredentialSnapshot) { v.ProviderMechanism = "group_disabled" },
		func(v *CredentialSnapshot) { v.ProviderMechanism = "" },
		func(v *CredentialSnapshot) { v.Provider = "openai-compatible-codex" },
		func(v *CredentialSnapshot) { v.ProviderMembers = []string{s.AuthID, "sibling"} },
		func(v *CredentialSnapshot) { v.AuthID, v.Provider = "claude:apikey:abcdef012345", "claude" },
	} {
		bad := s
		invalid(&bad)
		rejected := &NativeHost{Management: f.host.Management, Call: func(method string, in, out any) error {
			t.Fatalf("unrecognized route called %s", method)
			return nil
		}}
		if err := rejected.DeleteCredential(ctx, bad); !errors.Is(err, errProviderPrecondition) {
			t.Fatal("unsuitable route was not rejected before removal", err)
		}
		if absent, err := rejected.providerRouteAbsent(ctx, bad); err == nil || absent {
			t.Fatal("unsupported route treated as verified absent")
		}
	}
	f.reject = true
	if err := f.host.DeleteCredential(ctx, s); !errors.Is(err, errProviderPrecondition) || f.attempts != 1 || f.writes != 0 {
		t.Fatal("412 was replayed or incorrectly reported", err)
	}
}

func TestCodexRouteDeletionSerializesSiblingConfigWriters(t *testing.T) {
	f := newConfigAdapterFixture(t)
	first, second := f.codexSnapshot("single-key-one"), f.codexSnapshot("single-key-two")
	start := make(chan struct{})
	results := make(chan error, 2)
	go func() {
		<-start
		_, err := f.host.SetCredentialDisabled(t.Context(), first, true)
		results <- err
	}()
	go func() {
		<-start
		results <- f.host.DeleteCredential(t.Context(), second)
	}()
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal("one plugin writer conflicted with its sibling", err)
		}
	}
	keys := configList(f.groups["codex"][0]["keys"])
	if f.attempts != 2 || f.writes != 2 || len(keys) != 1 || keys[0]["api-key"] != "single-key-one" || !hasProviderWildcard(configStrings(keys[0]["excluded-models"])) {
		t.Fatal("one route operation overwrote its sibling")
	}
}

func TestCodexRouteDeletionRequiresCompleteConfirmation(t *testing.T) {
	for _, scenario := range []string{"present-id", "reused-index", "partial-model-catalog", "partial-credential-list", "missing-sdk-identity", "configured-id", "configured-index", "changed-sibling", "lost-reply", "ambiguous-404"} {
		t.Run(scenario, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			s := f.codexSnapshot("single-key-two")
			call := f.host.Call
			f.host.Call = func(method string, req, out any) error {
				if f.writes == 0 {
					return call(method, req, out)
				}
				if method == "host.auth.list" && scenario == "reused-index" {
					raw, _ := json.Marshal(map[string]any{"files": []any{providerObject{"id": "new.json", "auth_index": s.AuthIndex, "source": "file"}}})
					return decode(raw, out)
				}
				if method == "host.auth.list" && scenario == "missing-sdk-identity" {
					return decode([]byte(`{"files":[{"name":"disk-only.json","source":"file"}]}`), out)
				}
				if method == "host.auth.list" && scenario == "partial-credential-list" || method == "host.auth.models" && scenario == "partial-model-catalog" {
					return nil
				}
				if err := call(method, req, out); err != nil {
					return err
				}
				if method == "host.auth.models" && scenario == "present-id" {
					result := out.(*pluginapi.HostAuthModelsResponse)
					result.Credentials = append(result.Credentials, pluginapi.HostAuthModels{ID: s.AuthID, AuthIndex: "other-index"})
				}
				return nil
			}
			client := f.host.Management.client
			base := client.Transport
			client.Transport = connectionTransport(func(r *http.Request) (*http.Response, error) {
				switch r.URL.Path {
				case providerConfigPath + "/codex", "/v8/management/config/requests/proxy-url":
				default:
					t.Errorf("route removal called an unrelated endpoint %s", r.URL.Path)
				}
				resp, err := base.RoundTrip(r)
				if err != nil || r.URL.Path != providerConfigPath+"/codex" || f.writes == 0 {
					return resp, err
				}
				switch {
				case scenario == "lost-reply" && r.Method == http.MethodPut:
					resp.Body.Close()
					resp.Body = io.NopCloser(strings.NewReader(`{"status":`))
				case (scenario == "configured-id" || scenario == "configured-index") && r.Method == http.MethodGet:
					var groups []providerObject
					err := json.NewDecoder(resp.Body).Decode(&groups)
					resp.Body.Close()
					if err != nil {
						return nil, err
					}
					key := configList(groups[0]["keys"])[0]
					if scenario == "configured-id" {
						key["api-key"] = "single-key-two"
						delete(key, "auth_index")
					} else {
						key["auth_index"] = s.AuthIndex
					}
					raw, _ := json.Marshal(groups)
					resp.Body = io.NopCloser(strings.NewReader(string(raw)))
				case scenario == "changed-sibling" && r.Method == http.MethodGet:
					raw, err := io.ReadAll(resp.Body)
					resp.Body.Close()
					if err != nil {
						return nil, err
					}
					resp.Body = io.NopCloser(strings.NewReader(strings.ReplaceAll(string(raw), "single-key-one", "changed-surviving-key")))
				case scenario == "ambiguous-404" && r.Method == http.MethodGet:
					resp.Body.Close()
					resp.StatusCode, resp.Body = http.StatusNotFound, io.NopCloser(strings.NewReader(`{"error":"unavailable"}`))
				}
				return resp, nil
			})
			ctx, cancel := context.WithTimeout(t.Context(), 420*time.Millisecond)
			defer cancel()
			err := f.host.DeleteCredential(ctx, s)
			if err == nil || !strings.HasPrefix(err.Error(), "management_uncertain:") || f.writes != 1 || f.attempts != 1 || f.calls != 0 {
				t.Fatal("uncertain removal replayed or incorrectly confirmed", err)
			}
			if scenario != "changed-sibling" && scenario != "lost-reply" {
				if absent, _ := f.host.providerRouteAbsent(t.Context(), s); absent {
					t.Fatal("incomplete confirmation released an uncertain delete")
				}
			}
		})
	}
}

func TestCodexProviderCASAndOfflineProbe(t *testing.T) {
	f := newConfigAdapterFixture(t)
	ctx := context.Background()
	selected := f.selectedCodex("single-key-two")
	original := fingerprint(f.groups)
	active, err := f.host.CredentialSnapshot(ctx, selected.id, selected.index)
	if err != nil || active.Disabled {
		t.Fatal(active, err)
	}
	f.reject = true
	if _, err := f.host.SetCredentialDisabled(ctx, active, true); !errors.Is(err, errProviderPrecondition) || f.attempts != 1 {
		t.Fatal("412 was replayed or treated as an uncertain mutation", err)
	}
	f.reject = false
	disabled, err := f.host.SetCredentialDisabled(ctx, active, true)
	if err != nil || !disabled.Disabled || f.writes != 1 {
		t.Fatal(disabled, err)
	}
	e := Execution{AuthID: selected.id, AuthIndex: selected.index, ObjectType: objectProvider, Provider: "codex", Model: "alias", Prompt: "offline", ManagedProbe: &disabled, Parameters: Parameters{MaxTokens: 64}}
	sample := f.host.Execute(ctx, e)
	if sample.ExecutionStatus != "completed" || sample.Output != "4" || sample.Evidence.Path != providerConfigProbe || f.calls != 1 || f.lastKey != "single-key-two" || f.lastRequest["model"] != "wire" {
		t.Fatal(sample)
	}
	f.echo = true
	if s := f.host.Execute(ctx, e); s.ExecutionStatus == "completed" || strings.Contains(s.Output, "single-key-two") {
		t.Fatal("private setting echoed", s)
	}
	f.echo, f.redirect = false, true
	if s := f.host.Execute(ctx, e); s.ExecutionStatus == "completed" || f.redirects != 0 || f.writes != 1 {
		t.Fatal("redirect followed or verification wrote status", s)
	}
	restored, err := f.host.SetCredentialDisabled(ctx, disabled, false)
	if err != nil || restored.Disabled || f.writes != 2 || fingerprint(f.groups) != original {
		t.Fatal("Codex route restoration modified another key or configuration", err)
	}
}

func TestProviderAdapterRouteWildcardPreservesOtherExclusions(t *testing.T) {
	f := newConfigAdapterFixture(t)
	ctx := context.Background()
	var selected providerRoute
	for _, r := range f.routes() {
		if r.key["api-key"] == "single-key-one" {
			selected = r
		}
	}
	initial := fingerprint(f.groups)
	before, err := f.host.CredentialSnapshot(ctx, selected.id, selected.index)
	if err != nil {
		t.Fatal(err)
	}
	after, err := f.host.SetCredentialDisabled(ctx, before, true)
	if err != nil || !after.Disabled || after.ProviderMechanism != "excluded_models" || len(after.ProviderMembers) != 1 {
		t.Fatal(after, err)
	}
	group := f.groups["codex"][0]
	keys := configList(group["keys"])
	if !reflect.DeepEqual(configStrings(keys[0]["excluded-models"]), []string{"legacy-*", "*"}) || !reflect.DeepEqual(configStrings(keys[1]["excluded-models"]), []string{"other-*"}) {
		t.Fatal("wildcard write affected other patterns or keys")
	}
	restored, err := f.host.SetCredentialDisabled(ctx, after, false)
	if err != nil || restored.Disabled || initial != fingerprint(f.groups) || f.writes != 2 {
		t.Fatal("restore lost group inheritance or changed other settings", err)
	}
}

func TestProviderDirectoryCoverageAndUnverifiedRows(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		status     int
		verified   bool
	}{
		{"empty", "[]", 200, true}, {"absent", `{"error":"not_found"}`, 404, true},
		{"unreadable", "", 503, false}, {"invalid", "{", 200, false}, {"ambiguous 404", "", 404, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client, _ := NewManagementClient(server.URL)
			client.authorize(http.Header{"Authorization": {"Bearer offline"}})
			h := NativeHost{Management: client, Call: func(method string, request, response any) error {
				switch method {
				case "host.auth.list":
					return decode([]byte(`{"files":[{"id":"one.json","name":"one.json","auth_index":"one","provider":"codex","source":"file","status":"active"},{"name":"disk-only.json","source":"file"}]}`), response)
				case "host.auth.models":
					return decode([]byte(`{"credentials":[{"id":"one.json","auth_index":"one","provider":"codex","models":["m"]}]}`), response)
				default:
					t.Fatal("unexpected credential or model callback", method)
					return nil
				}
			}}
			state := &providerInventoryStatus{Verified: !tc.verified}
			targets, err := h.Targets(context.WithValue(context.Background(), providerInventoryStatusKey{}, state))
			if err != nil || state.Verified != tc.verified || len(targets) != 2 || objectType(targets[0]) != objectOAuth || !targets[0].EffectiveAvailable || objectType(targets[1]) != objectUnknown || !contains(targets[1].Reasons, "identity_missing") {
				t.Fatal(state, targets, err)
			}
		})
	}
}

func TestProviderPlanRejectsAmbiguousModelOrFamily(t *testing.T) {
	r := providerRoute{family: "codex", name: "example", base: "https://offline.invalid", unit: "route", executor: "codex", etag: `"` + strings.Repeat("a", 64) + `"`,
		group: providerObject{"models": []any{providerObject{"name": "wire-1", "alias": "same"}, providerObject{"name": "wire-2", "alias": "same"}, providerObject{"name": "other"}}}, disabled: true}
	r.id, r.index = r.identity()
	r.computeModels()
	target := configuredTarget(pluginapi.HostAuthModels{ID: r.id, AuthIndex: r.index, Provider: r.executor}, r)
	if !contains(target.Models, "same") || providerPlanProbeReason(target, []string{"same"}) == "" || providerPlanProbeReason(target, []string{"other"}) != "" {
		t.Fatal(target)
	}
	target.ProviderFamily = "gemini"
	if providerPlanProbeReason(target, []string{"other"}) == "" {
		t.Fatal("unsupported provider family did not block preview")
	}
}

func TestProviderConfigGroupsWithSameNameAndEndpointRemainDistinct(t *testing.T) {
	f := newConfigAdapterFixture(t)
	original := f.groups["codex"][0]
	copy := withoutProviderIndex(original)
	copy["keys"] = []any{providerObject{"api-key": "another-fixture-key"}}
	f.groups["codex"] = append(f.groups["codex"], copy)
	groups := func() map[string]string {
		m := make(map[string]string)
		rows, err := f.host.providerDirectory(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			if r.name == "Example" && r.family == "codex" {
				if r.conflict {
					t.Fatal("disjoint route identities were rejected")
				}
				m[configText(r.key["api-key"])] = r.groupID
			}
		}
		return m
	}
	before := groups()
	if len(before) != 3 || before["another-fixture-key"] == before["single-key-two"] {
		t.Fatal("merged two independent config groups")
	}
	slices.Reverse(f.groups["codex"])
	if !reflect.DeepEqual(before, groups()) {
		t.Fatal("provider group binding relies on list position")
	}
}
