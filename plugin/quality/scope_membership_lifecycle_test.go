package quality

import (
	"context"
	"strings"
	"testing"
)

func TestScopePreviewKeepsDisabledErrorSourcesAsCandidates(t *testing.T) {
	for _, scope := range []string{scopeAllCredentials, "single"} {
		t.Run(scope, func(t *testing.T) {
			f := managementTestFixture(t)
			owner := f.rule(t, disableCredential, false, false)
			owner.UpstreamErrorActions = map[string]string{"unauthorized": disableCredential}
			owner, err := f.engine.SaveRule(t.Context(), *owner, true)
			if err != nil {
				t.Fatal(err)
			}
			f.upstreamStatus = 401
			if rows, err := f.round(t, owner); err != nil || len(rows) != 1 || !f.entries["one"].Disabled {
				t.Fatal(rows, err)
			}
			r := f.rule(t, "observe_only", scope != "single", false)
			r.TargetScope = scope
			r, err = f.engine.SaveRule(t.Context(), *r, true)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := f.engine.previewRuleScope(context.Background(), *r)
			if err != nil || preview.Candidates[objectOAuth] != 1 || preview.Count != 0 || preview.Skipped != 1 || len(preview.SkipDetails) != 1 || preview.SkipDetails[0].Code != "error_policy_disabled" {
				t.Fatalf("scope silently omitted a selected disabled object: %+v, %v", preview, err)
			}
			if f.probes != 1 || len(f.patches) != 1 || f.disabledProbes != 0 {
				t.Fatal("preview must not probe or write CPA")
			}
		})
	}
}

func TestProviderScopeReportsCurrentDisableMechanism(t *testing.T) {
	for _, kind := range []string{"group", "wildcard", "both"} {
		t.Run(kind, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			group := f.groups["codex"][0]
			if kind != "wildcard" {
				group["disabled"] = true
			}
			if kind != "group" {
				configList(group["keys"])[0]["excluded-models"] = []any{"*"}
			}
			selected := f.selectedCodex("single-key-one").id
			en, _, _ := scopeFixture(t)
			en.host = f.host
			preview, err := en.previewRuleScope(t.Context(), Rule{TargetScope: scopeAll, ObjectTypes: []string{objectProvider}, RunConfig: RunConfig{Models: []string{"alias"}}})
			if err != nil {
				t.Fatal(err)
			}
			var reason string
			for _, d := range preview.OutOfScopeDetails {
				if d.AuthID == selected {
					reason = d.Reason
				}
			}
			if reason == "" || strings.Contains(reason, "配置组开关已关闭") != (kind != "wildcard") || strings.Contains(reason, "excluded-models") != (kind != "group") {
				t.Fatal("current disable cause was hidden behind historical handling", kind, reason)
			}
			if f.writes != 0 || f.calls != 0 {
				t.Fatal("scope reason read caused an external operation")
			}
		})
	}
}

func TestScopeCurrentMembershipSeparatesRecoveryFromSelection(t *testing.T) {
	f := managementTestFixture(t)
	f.add("disabled")
	entry := f.entries["disabled"]
	entry.Disabled, entry.Status = true, "disabled"
	f.entries["disabled"] = entry
	r := f.rule(t, "observe_only", true, false)
	preview, err := f.engine.previewRuleScope(t.Context(), *r)
	if err != nil || preview.Candidates[objectOAuth] != 1 || preview.Count != 1 || preview.OutOfScope != 1 || preview.OutOfScopeDetails[0].Code != "current_disabled" {
		t.Fatalf("all_enabled current membership: %+v %v", preview, err)
	}
	r.TargetScope = scopeAllCredentials
	r, err = f.engine.SaveRule(t.Context(), *r, true)
	if err != nil {
		t.Fatal(err)
	}
	preview, err = f.engine.previewRuleScope(t.Context(), *r)
	if err != nil || preview.Candidates[objectOAuth] != 2 || preview.Count != 2 || preview.RecoveryCount != 0 || preview.OutOfScope != 0 {
		t.Fatalf("all_credentials candidate and recovery permissions: %+v %v", preview, err)
	}
	rows, err := f.round(t, r)
	if err != nil || len(rows) != 2 || f.disabledProbes != 2 || len(f.patches) != 0 || !f.entries["disabled"].Disabled {
		t.Fatal("explicit inspection must preserve CPA disabled state", rows, err, f.disabledProbes, f.patches)
	}
}
