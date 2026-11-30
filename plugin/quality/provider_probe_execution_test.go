package quality

import "testing"

func TestCodexManagedProbeChecksCurrentRouteBeforeSending(t *testing.T) {
	f := newConfigAdapterFixture(t)
	group := f.groups["codex"][0]
	key := configList(group["keys"])[0]
	before := f.codexSnapshot("single-key-one")
	probe := Execution{
		ObjectType: objectProvider, AuthID: before.AuthID, AuthIndex: before.AuthIndex, Provider: before.Provider,
		IdentityVersion: before.providerIdentityVersion(), ManagedProbe: &before, Source: "scheduled_probe", Model: "alias", Parameters: Parameters{MaxTokens: 64},
	}

	group["models"] = []any{providerObject{"name": "current-wire", "alias": "alias"}}
	got := f.host.Execute(t.Context(), probe)
	if got.ExecutionStatus != "completed" || got.ResponseModel != "current-wire" || f.lastRequest["model"] != "current-wire" || f.calls != 1 {
		t.Fatal("the selected key did not probe its current mapping", got.Error)
	}
	for _, change := range []struct {
		name string
		edit func()
	}{
		{"selected model excluded", func() { key["excluded-models"] = []any{"alias"} }},
		{"selected route disabled", func() { key["excluded-models"] = []any{"*"} }},
		{"selected key replaced", func() {
			delete(key, "excluded-models")
			key["api-key"] = "replacement-key"
		}},
	} {
		change.edit()
		s := f.host.Execute(t.Context(), probe)
		if s.ExecutionStatus != "skipped" || s.Evidence.ResolvedModel != "" || f.calls != 1 || f.attempts != 0 {
			t.Fatalf("%s: status=%q calls=%d writes=%d", change.name, s.ExecutionStatus, f.calls, f.attempts)
		}
	}
}

func TestCodexProbeConfirmsSelectedRouteAfterTheRequest(t *testing.T) {
	for _, tc := range []struct {
		name, status  string
		startDisabled bool
		changed       bool
	}{
		{name: "unrelated configuration", status: "completed"},
		{name: "sibling key replaced", status: "completed"},
		{name: "selected route priority and exclusions", status: "completed"},
		{name: "selected model remapped", status: "completed"},
		{name: "upstream reports the new mapping", status: "incomplete"},
		{name: "disabled route loses model overrides", startDisabled: true, status: "completed"},
		{name: "selected key replaced", status: "failed", changed: true},
		{name: "selected route disabled", status: "failed", changed: true},
		{name: "selected route re-enabled", startDisabled: true, status: "failed", changed: true},
		{name: "unreadable directory", status: "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			group := f.groups["codex"][0]
			keys := configList(group["keys"])
			source := "scheduled_probe"
			if tc.startDisabled {
				keys[0]["excluded-models"] = []any{"*"}
				source = "manual_test"
			}
			before := f.codexSnapshot("single-key-one")
			f.afterRequest = func() {
				switch tc.name {
				case "unrelated configuration":
					f.groups["openai-compatibility"][0]["priority"] = 12
				case "sibling key replaced":
					keys[1]["api-key"] = "replacement-sibling"
				case "selected route priority and exclusions":
					keys[0]["priority"] = 12
					keys[0]["excluded-models"] = []any{"alias"}
				case "selected model remapped", "upstream reports the new mapping":
					group["models"] = []any{providerObject{"name": "new-wire", "alias": "alias"}}
					if tc.name == "upstream reports the new mapping" {
						f.responseBody = "data: " + `{"type":"response.completed","response":{"model":"new-wire","status":"completed","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":"4"}]}]}}` + "\n\n"
					}
				case "disabled route loses model overrides":
					delete(group, "models")
				case "selected key replaced":
					keys[0]["api-key"] = "replacement-key"
				case "selected route disabled":
					keys[0]["excluded-models"] = []any{"*"}
				case "selected route re-enabled":
					delete(keys[0], "excluded-models")
				case "unreadable directory":
					group["keys"] = nil
				}
			}
			s := f.host.Execute(t.Context(), Execution{
				ObjectType: objectProvider, AuthID: before.AuthID, AuthIndex: before.AuthIndex, IdentityVersion: before.providerIdentityVersion(),
				Provider: "codex", Model: "alias", Prompt: "offline", Source: source, ManagedProbe: &before, Parameters: Parameters{MaxTokens: 64},
			})
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.calls != 1 || f.attempts != 0 || f.lastKey != "single-key-one" || f.lastRequest["model"] != "wire" {
				t.Fatalf("unexpected probe: calls=%d writes=%d model=%v", f.calls, f.attempts, f.lastRequest["model"])
			}
			if s.ExecutionStatus != tc.status || s.Evidence.ConditionsChanged != tc.changed {
				t.Fatalf("status=%q changed=%v error=%q", s.ExecutionStatus, s.Evidence.ConditionsChanged, s.Error)
			}
			if tc.status == "completed" {
				if s.Error != "" || s.Output != "4" || s.ResponseModel != "wire" || s.Evidence.ResolvedModel != "wire" ||
					s.Evidence.AuthID != before.AuthID || s.Evidence.RequestedModel != "alias" || s.Evidence.PayloadFingerprint == "" {
					t.Fatal("completed answer lost its original request binding", s)
				}
			} else if s.Error == "" || s.Output != "" || s.Evidence.ResolvedModel != "" || s.UpstreamCondition != "" {
				t.Fatal("unconfirmed response supplied answer or upstream error evidence", s)
			}
		})
	}
}
