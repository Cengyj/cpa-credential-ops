package quality

import (
	"context"
	"testing"
)

func retainedProviderGroup(t *testing.T) (*Engine, *groupPolicyFixture, *Rule) {
	t.Helper()
	en, base, initial := scopeFixture(t)
	h := &groupPolicyFixture{Host: base, snapshots: map[string]CredentialSnapshot{}}
	en.host = h
	en.managed = make(map[string]*CredentialDisposition)
	rule := cloneRule(initial)
	rule.TargetScope, rule.Models, rule.Samples = scopeAllCredentials, []string{"alias"}, 1
	rule.LegacyProviderObservation, rule.ObjectTypes = false, []string{objectProvider}
	rule.Action, rule.AutoRestore = disableCredential, true
	rule.AuthorizedGroups = []string{"group"}
	en.rules[rule.ID] = rule
	for _, id := range []string{"a", "b"} {
		snapshot := CredentialSnapshot{AuthID: id, AuthIndex: "ix-" + id, Name: "group", Provider: "codex", ProviderGroupID: "group", ProviderMechanism: "group_disabled", ProviderMembers: []string{"a", "b"}, Disabled: true, Fingerprint: "old-config"}
		h.snapshots[id] = snapshot
		en.managed[id] = &CredentialDisposition{AuthID: id, RuleID: rule.ID, RuleRevision: rule.Revision, AnswerOwnerRuleID: rule.ID,
			State: "disabled", Operation: disableCredential, ActionID: "original-answer-action", Snapshot: snapshot, Models: []string{"alias"}}
	}
	return en, h, rule
}

func providerGroupRun(en *Engine, rule *Rule, snapshot CredentialSnapshot, verdict, batch string) *Run {
	cfg := Frozen{RunConfig: RunConfig{AuthID: snapshot.AuthID, Provider: snapshot.Provider, Models: []string{"alias"}, Samples: 1, Judge: Judge{Mode: "deterministic"}},
		ManagedProbe: &snapshot, RuleID: rule.ID, RuleRevision: rule.Revision, ScopeBatchID: batch, UpstreamErrorActions: rule.UpstreamErrorActions}
	run := &Run{ID: ID(), Config: cfg, Source: "scheduled_probe", Status: "completed", Samples: []Sample{{Model: "alias", Index: 0, ExecutionStatus: "completed", QualityVerdict: verdict,
		Evidence: Evidence{Path: "provider_config_probe", AuthID: snapshot.AuthID, RequestedModel: "alias", ResolvedModel: "wire", PayloadFingerprint: "frozen-request"}}}}
	en.runs[run.ID] = run
	return run
}

func decideProviderTestRun(en *Engine, rule *Rule, run *Run) {
	updates := changes()
	updates.runs[run.ID] = cloneRun(run)
	en.mu.Lock()
	en.decideManagedLocked(run, rule, updates)
	en.mu.Unlock()
}

func TestLegacyProviderGroupRetainsOwnershipWithNewEvidence(t *testing.T) {
	en, host, owner := retainedProviderGroup(t)
	observer := cloneRule(owner)
	observer.ID, observer.Action, observer.AutoRestore = "observer", "observe_only", false
	observer.UpstreamErrorActions = map[string]string{"unauthorized": disableCredential}
	en.rules[observer.ID] = observer
	for id, snapshot := range host.snapshots {
		snapshot.Fingerprint = "fresh-content"
		host.snapshots[id] = snapshot
	}
	first := providerGroupRun(en, owner, host.snapshots["a"], "correct", "renewed")
	providerGroupRun(en, owner, host.snapshots["b"], "correct", "renewed")
	decideProviderTestRun(en, owner, first)
	run := providerGroupRun(en, observer, host.snapshots["a"], "unknown", "error-batch")
	run.Samples[0].ExecutionStatus, run.Samples[0].UpstreamCondition = "failed", "unauthorized"
	decideProviderTestRun(en, observer, run)
	for _, id := range []string{"a", "b"} {
		d := en.managed[id]
		if len(host.writes) != 0 || len(host.deletes) != 0 || answerOwner(d) != owner.ID || d.RuleID != owner.ID ||
			d.ActionID != "original-answer-action" || !host.snapshots[id].Disabled || errorPolicyDisabled(d).Code != "" {
			t.Fatal("historical group changed state or ownership under a new rule", id)
		}
	}
}

func TestProviderGroupExternalEnableReconciliationIsAtomic(t *testing.T) {
	for _, scenario := range []string{"complete", "one-still-disabled", "new-membership", "missing-current-member", "ended-attention", "ended-deleted", "all-keys-replaced"} {
		t.Run(scenario, func(t *testing.T) {
			en, host, _ := retainedProviderGroup(t)
			if scenario == "ended-attention" || scenario == "ended-deleted" {
				for _, d := range en.managed {
					if scenario == "ended-attention" {
						d.State = "attention"
					} else {
						d.State, d.Operation = "deleted", deleteCredential
					}
				}
			}
			for id, snapshot := range host.snapshots {
				snapshot.Disabled, snapshot.Fingerprint = false, "updated-current-content"
				if scenario == "one-still-disabled" && id == "b" {
					snapshot.Disabled = true
				}
				if scenario == "new-membership" || scenario == "missing-current-member" {
					snapshot.ProviderMembers = []string{"a", "b", "c"}
				}
				host.snapshots[id] = snapshot
			}
			if scenario == "new-membership" {
				added := host.snapshots["a"]
				added.AuthID, added.AuthIndex = "c", "ix-c"
				host.snapshots["c"] = added
			}
			if scenario == "all-keys-replaced" {
				current := host.snapshots["a"]
				host.snapshots = make(map[string]CredentialSnapshot)
				for _, id := range []string{"c", "d"} {
					current.AuthID, current.AuthIndex, current.ProviderMembers = id, "ix-"+id, []string{"c", "d"}
					host.snapshots[id] = current
				}
			}
			targets, err := host.Targets(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			err = en.observeEnabledProviderGroupLocked(context.Background(), targets, en.managed["a"], host.CredentialSnapshot)
			wantEnabled := scenario != "one-still-disabled" && scenario != "missing-current-member"
			if (err == nil) != wantEnabled || len(host.writes) != 0 {
				t.Fatal(scenario, err, host.writes)
			}
			for _, id := range []string{"a", "b"} {
				if activeDisposition(en.managed[id]) == wantEnabled {
					t.Fatal("partial local group transition", scenario, id, en.managed[id].State)
				}
			}
		})
	}
}

func TestProviderKeyReplacementKeepsOldOwnershipOffCurrentEnabledRoutes(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en, _, _ := scopeFixture(t)
	en.host = f.host
	en.managed = make(map[string]*CredentialDisposition)
	group := f.groups["codex"][0]
	for _, key := range configList(group["keys"]) {
		key["excluded-models"] = []any{"*"}
	}
	ctx := context.Background()
	routes, err := f.host.providerDirectory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var oldIDs []string
	for _, route := range routes {
		if route.family != "codex" || route.name != "Example" {
			continue
		}
		snapshot, err := f.host.CredentialSnapshot(ctx, route.id, route.index)
		if err != nil {
			t.Fatal(err)
		}
		oldIDs = append(oldIDs, route.id)
		en.managed[route.id] = &CredentialDisposition{AuthID: route.id, RuleID: "old-owner", AnswerOwnerRuleID: "old-owner", ActionID: "old-action",
			State: "disabled", Operation: disableCredential, Snapshot: snapshot, UpstreamCondition: "unauthorized"}
	}
	if len(oldIDs) != 2 {
		t.Fatal("expected two retained group members", oldIDs)
	}
	for i, key := range configList(group["keys"]) {
		delete(key, "excluded-models")
		key["api-key"] = []string{"replacement-key-one", "replacement-key-two"}[i]
	}
	routes, err = f.host.providerDirectory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var selected providerRoute
	for _, route := range routes {
		if route.family == "codex" && route.name == "Example" {
			if contains(oldIDs, route.id) || en.managed[route.id] != nil {
				t.Fatal("mutable key identity incorrectly inherited old ownership")
			}
			selected = route
		}
	}
	config := RunConfig{AuthID: selected.id, Provider: selected.executor, Models: []string{"alias"}, QuestionID: "logic-boxes", Judge: Judge{Mode: "manual"}}
	run, err := en.Submit(ctx, config)
	if err != nil || run == nil || run.Config.AuthID != selected.id || f.calls != 0 || f.attempts != 0 {
		t.Fatal("old error source blocked current enabled replacement route", run, err)
	}
	for _, id := range oldIDs {
		if en.managed[id] == nil || answerOwner(en.managed[id]) != "old-owner" {
			t.Fatal("unmatched historical ownership was discarded", id)
		}
	}
}

func TestUnsupportedHistoricalProviderOwnershipSurvivesKeyRotation(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en, _, _ := scopeFixture(t)
	en.host = f.host
	en.managed = make(map[string]*CredentialDisposition)
	group := f.groups["openai-compatibility"][0]
	group["disabled"] = true
	const historicalGroup = "historical-compatible-group"
	var originalIDs []string
	for _, route := range f.routes() {
		if route.family != "openai-compatibility" || route.name != "Example" {
			continue
		}
		route.groupID = historicalGroup
		originalIDs = append(originalIDs, route.id)
		en.managed[route.id] = &CredentialDisposition{AuthID: route.id, RuleID: "owner", AnswerOwnerRuleID: "owner", ActionID: "original-action",
			State: "disabled", Operation: disableCredential, Snapshot: route.snapshot(), UpstreamCondition: "unauthorized"}
	}
	if len(originalIDs) != 2 {
		t.Fatal("fixture did not expose both original group members")
	}
	for i, key := range configList(group["keys"]) {
		key["api-key"] = []string{"fresh-one", "fresh-two"}[i]
	}
	rule := &Rule{ID: "new-rule", Revision: 1, Enabled: true, TargetScope: scopeAllCredentials,
		ObjectTypes: []string{objectProvider}, Action: disableCredential, AutoRestore: true, AuthorizedGroups: []string{historicalGroup},
		RunConfig: RunConfig{Models: []string{"alias"}, Samples: 1, QuestionID: "logic-boxes", Judge: Judge{Mode: "deterministic"}}}
	en.rules[rule.ID] = rule
	for _, disabled := range []bool{true, false, true} {
		group["disabled"] = disabled
		en.mu.Lock()
		_, matches, _, err := en.collectScopeLocked(t.Context(), rule, f.host.Targets, true)
		en.mu.Unlock()
		if err != nil || len(matches) != 2 {
			t.Fatal("expected exactly the two configured Codex routes", len(matches), err)
		}
		for _, match := range matches {
			if match.target.ProviderFamily != "codex" || match.target.ProviderGroupID == historicalGroup || match.recovery {
				t.Fatal("unsupported configuration reached dispatch", match.target.AuthID)
			}
		}
		for _, id := range originalIDs {
			d := en.managed[id]
			if d == nil || d.State != "disabled" || d.ActionID != "original-action" || errorPolicyDisabled(d).Code == "" || answerOwner(d) != "owner" {
				t.Fatal("unsupported configuration changed historical ownership", id)
			}
		}
	}
	en.rules["owner"] = &Rule{ID: "owner", Revision: 1}
	for _, id := range originalIDs {
		d := en.managed[id]
		if err := en.acknowledgeHandling(t.Context(), "owner", id, d.ActionID); err == nil || en.managed[id].State != "disabled" {
			t.Fatal("a Codex-only directory cannot acknowledge removal of a historical provider", id, err)
		}
	}
	if f.calls != 0 || f.attempts != 0 {
		t.Fatal("scope matching performed an upstream or CPA mutation")
	}
}
