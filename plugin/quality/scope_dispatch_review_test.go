package quality

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Exercise the same single-route optimization as NativeHost during execution.
type boundScopeHost struct{ *observationHost }

func (h *boundScopeHost) pinnedTarget(_ context.Context, id, index string) (Target, error) {
	for _, target := range h.targets {
		if target.AuthID == id && target.AuthIndex == index {
			return target, nil
		}
	}
	return Target{}, errors.New("fixture route not found")
}

func TestExecutionRespectsCurrentBoundProviderGroup(t *testing.T) {
	for _, change := range []string{"unchanged", "route left the group", "route disappeared"} {
		t.Run(change, func(t *testing.T) {
			first, second := policyProvider(), policyProvider()
			first.ProviderGroupID, first.ProviderDisableUnit = "group-a", "route"
			second.AuthID, second.AuthIndex, second.ProviderGroupID, second.ProviderDisableUnit = "other-route", "other-index", "group-a", "route"
			rule := Rule{Name: change, Enabled: true, TargetScope: "single", TargetGroup: first.ProviderGroupID, ObjectTypes: []string{objectProvider},
				RunConfig: RunConfig{QuestionID: "logic-boxes", Models: []string{"a"}, Samples: 1}}
			en, h, _ := scopeFixture(t, first, second)
			en.host = &boundScopeHost{en.host.(*observationHost)}
			r, err := en.SaveRule(t.Context(), rule, false)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := en.dispatchRule(t.Context(), r.ID, r.Revision, false)
			if err != nil || receipt.Count != 2 {
				t.Fatal("initial group was not fully admitted", receipt, err)
			}
			if change == "route left the group" {
				h.targets[0].ProviderGroupID = "group-b"
			} else if change == "route disappeared" {
				h.targets = h.targets[1:]
			}
			for task := en.nextRunnableLocked(); task != nil; task = en.nextRunnableLocked() {
				en.executeTask(task)
			}
			want := 2
			if change != "unchanged" {
				want = 1
			}
			if h.executeCalls != want {
				t.Fatalf("got %d model calls, want %d", h.executeCalls, want)
			}
			for _, run := range en.runs {
				if run.Config.AuthID == second.AuthID && run.Status != "completed" ||
					run.Config.AuthID == first.AuthID && change != "unchanged" && len(run.Samples) != 0 {
					t.Fatalf("wrong group member result for %s: %s", run.Config.AuthID, run.Status)
				}
			}
		})
	}
}

func TestFixedProviderDependencyDirectoryEvidence(t *testing.T) {
	ctx := context.Background()
	for _, role := range []string{"judge", "control"} {
		for _, present := range []bool{false, true} {
			t.Run(role+map[bool]string{true: "-partial-row", false: "-missing-row"}[present], func(t *testing.T) {
				file, provider := scopedTarget("one.json", "a"), policyProvider()
				file.ComparisonIdentity, provider.ComparisonIdentity = "account", "external"
				provider.AuthID, provider.Provider = "codex:apikey:0123456789ab", "codex"
				en, h, _ := scopeFixture(t, file, provider)
				config := RunConfig{AuthID: file.AuthID, Provider: file.Provider, Models: []string{"a"}, QuestionID: "logic-boxes"}
				if role == "judge" {
					config.Judge = Judge{Mode: "llm", Provider: provider.Provider, AuthID: provider.AuthID, Model: "a"}
				} else {
					config.ControlAuthID, config.ControlProvider = provider.AuthID, provider.Provider
				}
				rule, err := en.SaveRule(ctx, Rule{Name: role, TargetScope: "single", ObjectTypes: []string{objectOAuth}, Enabled: true, RunConfig: config}, false)
				if err != nil {
					t.Fatal(err)
				}
				original := en.host
				en.host = partialProviderDirectory{original}
				if !present {
					h.targets = h.targets[:1]
				} else {
					h.targets[1].EffectiveAvailable = false
				}
				preview, err := en.previewRuleScope(ctx, *rule)
				if err != nil {
					t.Fatal(err)
				}
				receipt, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
				if err != nil {
					t.Fatal(err)
				}
				for _, d := range []ruleDispatch{preview, receipt} {
					if d.Verified || d.Count != 0 || d.Skipped != 1 || len(d.SkipDetails) != 1 || d.SkipDetails[0].Code != "provider_directory_unavailable" || !strings.Contains(d.SkipDetails[0].Reason, "目录") || !strings.Contains(d.SkipDetails[0].Reason, map[string]string{"judge": "判题", "control": "对照"}[role]) {
						t.Fatalf("missing dependency coverage or cause for %s: %+v", role, d)
					}
				}
				run := en.runs[receipt.RunID]
				if len(en.queue) != 0 || h.executeCalls != 0 || run == nil || run.Status != "skipped" || run.SkipDetail == nil || run.SkipDetail.AuthID != file.AuthID || run.Config.AuthID != file.AuthID || run.Config.ProviderObservation || run.UpstreamCondition != "" {
					t.Fatal("dependency failure changed the subject or triggered execution", run)
				}
				en.host, h.targets = original, []Target{file, provider}
				restored, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
				if err != nil || !restored.Verified || restored.Count != 1 || restored.Skipped != 0 {
					t.Fatal("restored provider dependency was not readmitted", restored, err)
				}
			})
		}
	}
}

func TestProviderDirectoryOutageDoesNotMaskMissingFileControl(t *testing.T) {
	ctx := context.Background()
	file, control := scopedTarget("subject.json", "a"), scopedTarget("control.json", "a")
	file.Provider, control.Provider = "codex", "codex"
	file.ComparisonIdentity, control.ComparisonIdentity = "subject", "control"
	en, h, _ := scopeFixture(t, file, control)
	rule, err := en.SaveRule(ctx, Rule{Name: "independent files", Enabled: true, TargetScope: "single", ObjectTypes: []string{objectOAuth},
		RunConfig: RunConfig{AuthID: file.AuthID, Provider: file.Provider, Models: []string{"a"}, QuestionID: "logic-boxes", ControlAuthID: control.AuthID, ControlProvider: control.Provider}}, false)
	if err != nil {
		t.Fatal(err)
	}
	en.host, h.targets = partialProviderDirectory{en.host}, []Target{file}
	receipt, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
	if err != nil || !receipt.Verified || receipt.Count != 0 || len(receipt.SkipDetails) != 1 || receipt.SkipDetails[0].Code != "dependency_unavailable" || len(en.queue) != 0 || h.executeCalls != 0 {
		t.Fatal("file control was conflated with a missing provider configuration", receipt, err)
	}
}

func TestQueuedCatalogCheckKeepsCurrentGroupAndModelEvidence(t *testing.T) {
	ctx := context.Background()
	for _, change := range []string{"unchanged", "left the group", "model registered", "catalog unverified"} {
		t.Run(change, func(t *testing.T) {
			member := policyProvider()
			member.ProviderGroupID, member.ProviderDisableUnit = "bound group", "route"
			en, h, _ := scopeFixture(t, member)
			en.host = &boundScopeHost{en.host.(*observationHost)}
			rule, err := en.SaveRule(ctx, Rule{Name: "catalog", Enabled: true, TargetScope: "single", TargetGroup: member.ProviderGroupID, ObjectTypes: []string{objectProvider},
				RunConfig: RunConfig{QuestionID: "logic-boxes", Models: []string{"missing"}}}, false)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
			if err != nil || receipt.Count != 1 {
				t.Fatal(receipt, err)
			}
			switch change {
			case "left the group":
				h.targets[0].ProviderGroupID = "another group"
			case "model registered":
				h.targets[0].Models = append(h.targets[0].Models, "missing")
			case "catalog unverified":
				h.targets[0].catalogVerified = false
			}
			task := en.nextRunnableLocked()
			if task == nil || task.frozen.CatalogMissingModel != "missing" {
				t.Fatal("missing frozen catalog task")
			}
			en.executeTask(task)
			run := en.runs[task.id]
			want := "blocked"
			if change == "unchanged" {
				want = "completed"
			}
			if run.Status != want || run.CredentialAction != "" || h.executeCalls != 0 || len(run.Samples) != 0 {
				t.Fatal("catalog check ignored current evidence or caused a model call", run.Status, run.Error, h.executeCalls)
			}
		})
	}
}

func TestFixedProviderHistoricalStopNeedsCurrentDirectory(t *testing.T) {
	ctx := context.Background()
	for _, binding := range []string{"route", "group"} {
		t.Run(binding, func(t *testing.T) {
			provider := policyProvider()
			provider.AuthID, provider.Provider, provider.ProviderGroupID, provider.ProviderDisableUnit = "codex:apikey:0123456789ab", "codex", "group", "group"
			en, h, _ := scopeFixture(t, provider)
			draft := Rule{Name: binding, Enabled: true, TargetScope: "single", ObjectTypes: []string{objectProvider}, RunConfig: RunConfig{QuestionID: "logic-boxes", Models: []string{"a"}}}
			if binding == "route" {
				draft.AuthID, draft.Provider, draft.TargetAuthIndex = provider.AuthID, provider.Provider, provider.AuthIndex
			} else {
				draft.TargetGroup = provider.ProviderGroupID
			}
			rule, err := en.SaveRule(ctx, draft, false)
			if err != nil {
				t.Fatal(err)
			}
			old := &CredentialDisposition{AuthID: provider.AuthID, State: "disabled", RuleID: rule.ID, Operation: disableCredential, UpstreamCondition: "unauthorized", Snapshot: CredentialSnapshot{AuthID: provider.AuthID, AuthIndex: provider.AuthIndex, Provider: provider.Provider, ProviderGroupID: provider.ProviderGroupID, ProviderMechanism: "group_disabled", Disabled: true}}
			en.managed = map[string]*CredentialDisposition{provider.AuthID: old}
			original := en.host
			en.host, h.targets = partialProviderDirectory{original}, nil
			preview, err := en.previewRuleScope(ctx, *rule)
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range []ruleDispatch{preview, receipt} {
				if d.Verified || d.Count != 0 || d.Skipped != 1 || len(d.SkipDetails) != 1 || d.SkipDetails[0].Code != "provider_directory_unavailable" || !strings.Contains(d.Reason, "目录") {
					t.Fatal("missing current provider status was reported as a new confirmed stop", d)
				}
			}
			provider.ManualDisabled, provider.EffectiveAvailable, provider.RuntimeStatus = true, false, "disabled"
			en.host, h.targets = original, []Target{provider}
			current, err := en.dispatchRule(ctx, rule.ID, rule.Revision, false)
			if err != nil || !current.Verified || current.Count != 0 || current.Skipped != 1 || len(current.SkipDetails) != 1 || current.SkipDetails[0].Code != "error_policy_disabled" || len(en.queue) != 0 || h.executeCalls != 0 || en.managed[provider.AuthID] != old {
				t.Fatal("verified disabled route lost its suppression or original history", current, err)
			}
		})
	}
}

type finalGroupHost struct {
	*groupPolicyFixture
	fileID string
}

func (h finalGroupHost) Targets(ctx context.Context) ([]Target, error) {
	targets, err := h.groupPolicyFixture.Targets(ctx)
	for i := range targets {
		if targets[i].AuthID == h.fileID {
			targets[i].IsProvider, targets[i].ProviderGroupID, targets[i].ObjectType = false, "", objectOAuth
		}
	}
	return targets, err
}

func (h finalGroupHost) pinnedTarget(ctx context.Context, id, index string) (Target, error) {
	targets, _ := h.Targets(ctx)
	for _, target := range targets {
		if target.AuthID == id && target.AuthIndex == index {
			return target, nil
		}
	}
	return Target{}, errors.New("fixture route not found")
}

func TestSelectedCodexGroupHandlesWrongAnswersPerRoute(t *testing.T) {
	for _, tc := range []struct {
		name, action, verdict, want string
	}{
		{"observe", "observe_only", "incorrect", "observe_only"},
		{"disable", disableCredential, "incorrect", "credential_suspended"},
		{"delete", deleteCredential, "incorrect", "credential_removed"},
		{"unknown", deleteCredential, "unknown", "insufficient_evidence"},
		{"correct", deleteCredential, "correct", "observe_only"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			en, host, rule := retainedProviderGroup(t)
			en.host = finalGroupHost{groupPolicyFixture: host}
			en.managed = make(map[string]*CredentialDisposition)
			rule.Action, rule.TargetScope, rule.TargetGroup = tc.action, "single", "group"
			for id, snapshot := range host.snapshots {
				snapshot.Disabled, snapshot.ProviderMechanism = false, "excluded_models"
				snapshot.ProviderMembers = []string{id}
				host.snapshots[id] = snapshot
			}
			run := providerGroupRun(en, rule, host.snapshots["a"], tc.verdict, "frozen")
			providerGroupRun(en, rule, host.snapshots["b"], "correct", "frozen")
			decideProviderTestRun(en, rule, run)
			if got := en.runs[run.ID].ActionStatus; got != tc.want {
				t.Fatal("unexpected route disposition", got, tc.want)
			}
			if host.snapshots["b"].AuthID != "b" || host.snapshots["b"].Disabled || en.managed["b"] != nil {
				t.Fatal("the sibling route was modified")
			}
		})
	}
}

func TestProviderRecoveryRejectsContradictoryRouteEvidence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Run)
	}{
		{"sample error", func(r *Run) { r.Samples[0].Error = "connection closed" }},
		{"upstream condition", func(r *Run) { r.Samples[0].UpstreamCondition = "unauthorized" }},
		{"refusal", func(r *Run) { r.Samples[0].ExecutionStatus = "refused" }},
		{"truncation", func(r *Run) { r.Samples[0].ExecutionStatus = "incomplete" }},
		{"run error", func(r *Run) { r.Error = "connection closed" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			en, host, owner := retainedProviderGroup(t)
			current := host.snapshots["a"]
			current.ProviderMechanism, current.ProviderMembers = "excluded_models", []string{"a"}
			host.snapshots["a"], en.managed["a"].Snapshot = current, current
			first := providerGroupRun(en, owner, current, "correct", "frozen")
			tc.change(first)
			decideProviderTestRun(en, owner, first)
			if len(host.writes) != 0 || !host.snapshots["a"].Disabled || !host.snapshots["b"].Disabled || answerOwner(en.managed["a"]) != owner.ID || answerOwner(en.managed["b"]) != owner.ID {
				t.Fatal("contradictory evidence restored a Codex route", host.writes, en.runs[first.ID].ActionStatus)
			}
		})
	}
}
