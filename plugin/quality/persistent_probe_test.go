package quality

import (
	"testing"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func checkPersistentProbeBody(t *testing.T, body map[string]any) {
	t.Helper()
	reasoning, _ := body["reasoning"].(map[string]any)
	if body["model"] != persistentModel || body["reasoning_effort"] != nil || reasoning["effort"] != "disabled" ||
		body["stream"] != true || body["store"] != false || body["max_output_tokens"] != float64(4096) || body["input"] == nil {
		t.Fatal("persistent probe did not send an exact Responses request")
	}
}

func TestPersistentConfiguredProbe(t *testing.T) {
	for _, tc := range []struct {
		name, wire string
		disabled   bool
	}{
		{"active", persistentModel, false},
		{"disabled", persistentModel, true},
		{"alias collision", "other-model", false},
		{"model suffix", persistentModel + "(high)", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			group := f.groups["codex"][0]
			group["models"] = []any{providerObject{"name": tc.wire, "alias": persistentModel}}
			if tc.disabled {
				configList(group["keys"])[0]["excluded-models"] = []any{"*"}
			}
			route := f.selectedCodex("single-key-one")
			original := f.host.Call
			f.host.Call = func(method string, request, response any) error {
				err := original(method, request, response)
				if out, ok := response.(*pluginapi.HostAuthModelsResponse); ok && !tc.disabled {
					for i := range out.Credentials {
						if out.Credentials[i].ID == route.id {
							out.Credentials[i].Models = []string{persistentModel}
						}
					}
				}
				return err
			}
			e := Execution{Source: "manual_test", ObjectType: objectProvider, AuthID: route.id, AuthIndex: route.index,
				Provider: "codex", Model: persistentModel, Prompt: "offline", Parameters: Parameters{MaxTokens: 4096, ReasoningEffort: persistentEffort}}
			if tc.disabled {
				snapshot := f.codexSnapshot("single-key-one")
				e.ManagedProbe = &snapshot
			}
			result := f.host.Execute(t.Context(), e)
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.attempts != 0 || f.writes != 0 {
				t.Fatal("manual probe attempted to change a route")
			}
			if tc.wire != persistentModel {
				if f.calls != 0 || result.ExecutionStatus != "skipped" {
					t.Fatal("persistent mode was applied to another upstream model")
				}
				return
			}
			if f.calls != 1 || f.lastKey != "single-key-one" || result.ExecutionStatus != "completed" {
				t.Fatalf("configured probe did not use its original key once: %s", result.Error)
			}
			checkPersistentProbeBody(t, f.lastRequest)
		})
	}
}

func TestPersistentDisabledFileProbe(t *testing.T) {
	for _, tc := range []struct {
		name, provider, alias string
	}{
		{"bound", "codex", ""},
		{"alias collision", "codex", "another-model"},
		{"chat", "openai", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newManualWireFixture(t, tc.provider)
			f.registered = []string{persistentModel}
			if tc.alias != "" {
				f.aliases = map[string][]map[string]string{"codex": {{"name": tc.alias, "alias": persistentModel}}}
			}
			target, snapshot := f.host.manualProbeTarget(t.Context(), f.target)
			if target.ManualProbeReason != "" || !snapshot.Disabled {
				t.Fatal("missing disabled binding", target.ManualProbeReason)
			}
			e := Execution{Source: "manual_test", ObjectType: objectOAuth, AuthID: target.AuthID, AuthIndex: target.AuthIndex, Provider: target.Provider,
				ManagedProbe: &snapshot, Model: persistentModel, Prompt: "offline", Parameters: Parameters{MaxTokens: 4096, ReasoningEffort: persistentEffort}}
			result := f.host.Execute(t.Context(), e)
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.writes != 0 || f.file["disabled"] != true {
				t.Fatal("manual probe changed a disabled credential")
			}
			if tc.alias != "" || tc.provider != "codex" {
				if f.calls != 0 || result.ExecutionStatus != "skipped" {
					t.Fatal("persistent mode escaped the exact Codex model binding")
				}
				return
			}
			if f.calls != 1 || result.ExecutionStatus != "completed" {
				t.Fatalf("pinned file probe failed: %s", result.Error)
			}
			checkPersistentProbeBody(t, f.last)
		})
	}
}
