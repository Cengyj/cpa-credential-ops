package quality

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestConfiguredRouteIdentity(t *testing.T) {
	for _, tc := range []struct{ id, executor, family string }{
		{"codex:apikey:abcdef012345", "codex", "codex"},
		{"vertex:apikey:abcdef012345-1", "vertex", "vertex"},
		{"gemini-interactions:apikey:abcdef012345", "gemini-interactions", "interactions"},
		{"openai-compatibility:a:b:abcdef012345", "openai-compatible-a:b", "openai-compatibility"},
		{"openai-compatibility:openai-compatible-a:abcdef012345", "openai-compatible-a", "openai-compatibility"},
		{"openai-compatibility:openai-compatibility:abcdef012345", "openai-compatibility", "openai-compatibility"},
		{"openai-compatibility:a:abcdef012345", "openai-compatible-b", ""},
		{"codex:apikey:abcdef012345.json", "codex", ""},
		{"future:apikey:abcdef012345", "future", "future"},
		{"account.json", "codex", ""},
	} {
		if got := providerFamily(tc.id, tc.executor); got != tc.family {
			t.Errorf("%q, %q: got %q, want %q", tc.id, tc.executor, got, tc.family)
		}
	}
}

func TestUnsupportedProviderOriginsCannotUseFileOrModelCallbacks(t *testing.T) {
	h := &NativeHost{Call: func(method string, _, _ any) error {
		t.Fatalf("a rejected origin invoked %s", method)
		return nil
	}}
	ctx := t.Context()
	file := &CredentialSnapshot{AuthID: "file.json", AuthIndex: "file", Provider: "codex"}
	configured := &CredentialSnapshot{AuthID: "codex:apikey:abcdef012345", AuthIndex: "one", Provider: "codex", ProviderMechanism: "excluded_models"}
	for _, e := range []Execution{
		{AuthID: "claude:apikey:abcdef012345", Provider: "claude", ObjectType: objectProvider},
		{AuthID: "future:apikey:abcdef012345", Provider: "codex"},
		{AuthID: "openai-compatibility:codex:abcdef012345", Provider: "codex", ObjectType: objectProvider},
		{AuthID: configured.AuthID, Provider: "codex", ObjectType: objectOAuth},
		{AuthID: configured.AuthID, Provider: "other", ObjectType: objectProvider},
		{AuthID: configured.AuthID, Provider: "codex", ObjectType: objectProvider, ManagedProbe: file},
		{AuthID: configured.AuthID, Provider: "codex", ObjectType: objectProvider},
		{AuthID: file.AuthID, Provider: "codex", ObjectType: objectProvider},
		{AuthID: file.AuthID, Provider: "codex", ObjectType: objectOAuth, ManagedProbe: configured},
		{AuthID: file.AuthID, Provider: "codex", ObjectType: objectUnknown},
		{AuthID: file.AuthID, Provider: "codex", ObjectType: "unrecognized"},
	} {
		if sample := h.Execute(ctx, e); sample.ExecutionStatus != "skipped" || sample.QualityVerdict != "unknown" {
			t.Fatalf("admitted conflicting execution %q/%q/%q", e.AuthID, e.ObjectType, e.Provider)
		}
	}
	for _, id := range []string{"claude:apikey:abcdef012345", "future:apikey:abcdef012345", "openai-compatibility:codex:abcdef012345", configured.AuthID} {
		stripped := CredentialSnapshot{AuthID: id, AuthIndex: "one", Provider: "codex"}
		if _, _, _, err := h.credentialProfile(ctx, id, stripped.AuthIndex); err == nil {
			t.Fatalf("accepted a provider as a file source: %s", id)
		}
		if _, err := h.SetCredentialDisabled(ctx, stripped, true); err == nil {
			t.Fatalf("accepted a provider as a file status target: %s", id)
		}
		if err := h.DeleteCredential(ctx, stripped); err == nil {
			t.Fatalf("accepted a provider as a file removal target: %s", id)
		}
	}
}

func TestCodexDirectoryAbsencePreservesLegacyProviderOwnership(t *testing.T) {
	en, _, _ := scopeFixture(t)
	en.managed = make(map[string]*CredentialDisposition)
	for _, tc := range []struct{ id, provider, mechanism string }{
		{"openai-compatibility:codex:abcdef012345", "openai-compatible-codex", "group_disabled"},
		{"claude:apikey:abcdef012345", "claude", "excluded_models"},
		{"future:apikey:abcdef012345", "future", ""},
		{"codex:apikey:abcdef012345", "other", "excluded_models"},
	} {
		en.managed[tc.id] = &CredentialDisposition{AuthID: tc.id, ActionID: "prior-action", State: "disabled", Snapshot: CredentialSnapshot{
			AuthID: tc.id, AuthIndex: "prior-index", Provider: tc.provider, ProviderGroupID: "prior-group", ProviderMechanism: tc.mechanism,
		}}
	}
	if err := en.observeMissingEntriesLocked(t.Context(), nil, true); err != nil {
		t.Fatal(err)
	}
	for id, d := range en.managed {
		if d.State != "disabled" || d.ActionID != "prior-action" {
			t.Fatalf("Codex-only inventory altered historical ownership for %s", id)
		}
	}
}

func TestCodexDefaultModelsUseOnlyTheRegisteredNames(t *testing.T) {
	f := newConfigAdapterFixture(t)
	group := f.groups["codex"][0]
	delete(group, "models")
	group["prefix"] = "team"
	selected := f.selectedCodex("single-key-one")
	call := f.host.Call
	f.host.Call = func(method string, request, response any) error {
		if err := call(method, request, response); err != nil {
			return err
		}
		if method == "host.auth.models" {
			rows := response.(*pluginapi.HostAuthModelsResponse).Credentials
			for i := range rows {
				if rows[i].ID == selected.id && len(rows[i].Models) > 0 {
					rows[i].Models = []string{"team/fixture-model", "fixture-model", "legacy-blocked"}
				}
			}
		}
		return nil
	}
	ctx := t.Context()
	target, err := f.host.pinnedTarget(ctx, selected.id, selected.index)
	if err != nil || target.ProviderFamily != "codex" || target.IdentityVersion == "" || providerPlanProbeReason(target, []string{"team/fixture-model"}) != "" ||
		target.reasoningModelIDs["team/fixture-model"] != "fixture-model" {
		t.Fatal("the registered default model did not bind to its configured route", err)
	}
	execution := Execution{ObjectType: objectProvider, AuthID: selected.id, AuthIndex: selected.index, IdentityVersion: target.IdentityVersion,
		Provider: "codex", Model: "team/fixture-model", Prompt: "offline fixture", Parameters: Parameters{MaxTokens: 16}}
	if sample := f.host.Execute(ctx, execution); sample.ExecutionStatus != "completed" || f.lastRequest["model"] != "fixture-model" ||
		f.lastKey != "single-key-one" || f.calls != 1 || f.attempts != 0 {
		t.Fatal("default model did not use its original name and selected key", sample.Error)
	}
	for _, model := range []string{"team/not-registered", "legacy-blocked"} {
		e := execution
		e.Model = model
		if sample := f.host.Execute(ctx, e); sample.ExecutionStatus != "skipped" || f.calls != 1 {
			t.Fatalf("sent unregistered or excluded model %q", model)
		}
	}
	group["models"] = []any{providerObject{"name": "replacement", "alias": "fixture-model"}}
	if sample := f.host.Execute(ctx, execution); sample.ExecutionStatus != "completed" || sample.ResponseModel != "replacement" ||
		f.lastRequest["model"] != "replacement" || f.lastKey != "single-key-one" || f.calls != 2 {
		t.Fatal("the same registered route did not use its current unique model mapping", sample.Error)
	}
	group["models"] = []any{providerObject{"name": "configured-wire", "alias": "different"}}
	execution.IdentityVersion = ""
	if sample := f.host.Execute(ctx, execution); sample.ExecutionStatus != "skipped" || f.calls != 2 {
		t.Fatal("explicit mappings were supplemented from default catalog names")
	}
	delete(group, "models")
	configList(group["keys"])[0]["excluded-models"] = []any{"*"}
	snapshot, err := f.host.CredentialSnapshot(ctx, selected.id, selected.index)
	if err != nil || !snapshot.Disabled {
		t.Fatal("missing disabled route snapshot", err)
	}
	execution.ManagedProbe = &snapshot
	if sample := f.host.Execute(ctx, execution); sample.ExecutionStatus != "skipped" || f.calls != 2 || f.writes != 0 {
		t.Fatal("a disabled default-model route guessed an unregistered upstream mapping")
	}
}

func TestConfiguredRoutesRequireMatchingPublicInventory(t *testing.T) {
	id, _ := (providerRoute{family: "codex", executor: "codex", key: providerObject{"api-key": "fixture-only-hidden-value"}}).identity()
	compat, _ := (providerRoute{family: "openai-compatibility", executor: "openai-compatible-codex", name: "Codex"}).identity()
	var config atomic.Value
	config.Store(`[{"name":"lab","keys":[{"auth_index":"p","api-key":"fixture-only-hidden-value"}]}]`)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != providerConfigPath+"/codex" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(config.Load().(string)))
	}))
	defer server.Close()
	m, err := NewManagementClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	m.authorize(http.Header{"Authorization": {"Bearer offline"}})
	h := &NativeHost{Management: m}
	rows := []pluginapi.HostAuthModels{
		{ID: "file.json", AuthIndex: "f", Provider: "codex", Models: []string{"shared"}},
		{ID: id, AuthIndex: "p", Provider: "codex", Models: []string{"shared"}},
		{ID: compat, AuthIndex: "c", Provider: "codex", Models: []string{"shared"}},
		{ID: "claude:apikey:abcdef012345", AuthIndex: "d", Provider: "codex", Models: []string{"shared"}},
	}
	h.Call = func(method string, request, response any) error {
		switch method {
		case "host.auth.list":
			return decode([]byte(`{"files":[{"id":"file.json","name":"file.json","auth_index":"f","provider":"codex","status":"active","source":"file"}]}`), response)
		case "host.auth.models":
			index := request.(pluginapi.HostAuthModelsRequest).AuthIndex
			for _, row := range rows {
				if index == "" || row.AuthIndex == index {
					out := response.(*pluginapi.HostAuthModelsResponse)
					out.Credentials = append(out.Credentials, row)
				}
			}
		case "host.auth.get_runtime":
			return errors.New("no file runtime")
		default:
			t.Fatalf("unexpected callback %s", method)
		}
		return nil
	}
	ctx := context.Background()
	targets, err := h.Targets(ctx)
	if err != nil || len(targets) != 2 || targets[0].IsProvider || !targets[0].EffectiveAvailable ||
		!targets[1].IsProvider || !targets[1].EffectiveAvailable || targets[1].RuntimeStatus != "registered" ||
		targets[1].ProviderName != "lab" || targets[1].ProviderFamily != "codex" || targets[0].ProviderFamily != "" {
		t.Fatalf("unexpected joined projections: %+v, %v", targets, err)
	}
	packet, err := json.Marshal(targets)
	if err != nil || strings.Contains(string(packet), "fixture-only-hidden-value") {
		t.Fatal("public target exposed a private config field")
	}
	config.Store(`[{"name":"lab","keys":[{"api-key":"fixture-only-hidden-value"}]}]`)
	missing, err := h.Targets(ctx)
	if err != nil || len(missing) != 2 || missing[1].ProviderGroupID != targets[1].ProviderGroupID || missing[1].ProviderFamily != "" ||
		missing[1].EffectiveAvailable || missing[1].identityVerified || !contains(missing[1].Reasons, "provider_route_unverified") {
		t.Fatal("a member without a published index lost its diagnostic group or acquired execution authority", err)
	}
	for _, changes := range []string{
		`[]`, `{}`,
		`[{"disabled":true,"keys":[{"auth_index":"p"}]}]`,
		`[{"keys":[{"auth_index":"p"},{"auth_index":"p"}]}]`,
	} {
		config.Store(changes)
		current, err := h.pinnedTarget(ctx, id, "p")
		if err == nil && (!current.IsProvider || current.EffectiveAvailable) {
			t.Fatalf("stale or ambiguous route was admitted: %+v, %v", current, err)
		}
	}
}
