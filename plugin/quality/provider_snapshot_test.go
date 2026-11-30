package quality

import (
	"encoding/json"
	"testing"
	"time"
)

func TestProviderProbeSnapshotAndFrozenIdentity(t *testing.T) {
	before := CredentialSnapshot{
		AuthID: "route", AuthIndex: "index", Name: "group", Provider: "codex",
		ProviderGroupID: "group-id", ProviderMechanism: "excluded_models", ProviderMembers: []string{"route"},
		Fingerprint: "old-content", ProviderETag: "old-revision", ProviderExclusionSource: "inherited", Disabled: true,
	}
	after := before
	after.Fingerprint, after.ProviderETag, after.ProviderExclusionSource = "new-content", "new-revision", "explicit"
	after.UpdatedAt, after.FileModifiedAt = time.Now(), time.Now()
	if !sameSnapshot(before, after) || !sameManualProbeSnapshot(after, before) || before.providerIdentityVersion() != after.providerIdentityVersion() {
		t.Fatal("non-identity changes invalidated a probe against the same disabled route")
	}
	if sameRetainedSnapshot(before, after) {
		t.Fatal("a provider write accepted a different configuration fingerprint")
	}
	for name, change := range map[string]func(*CredentialSnapshot){
		"id":        func(s *CredentialSnapshot) { s.AuthID = "replacement" },
		"index":     func(s *CredentialSnapshot) { s.AuthIndex = "another" },
		"name":      func(s *CredentialSnapshot) { s.Name = "another" },
		"provider":  func(s *CredentialSnapshot) { s.Provider = "another" },
		"group":     func(s *CredentialSnapshot) { s.ProviderGroupID = "another" },
		"mechanism": func(s *CredentialSnapshot) { s.ProviderMechanism = "group_disabled" },
		"members":   func(s *CredentialSnapshot) { s.ProviderMembers = []string{"route", "another"} },
		"enabled":   func(s *CredentialSnapshot) { s.Disabled = false },
	} {
		next := after
		change(&next)
		if sameSnapshot(before, next) || sameManualProbeSnapshot(next, before) || before.providerIdentityVersion() == next.providerIdentityVersion() {
			t.Errorf("probe accepted a change of %s", name)
		}
	}
}

func TestQueuedProviderRuleUsesRouteStateForAnswersAndCurrentConfigForWrites(t *testing.T) {
	for _, tc := range []struct {
		name, wantAction string
		editTarget       bool
		wantWrites       int
	}{
		{name: "sibling key edited", wantAction: "credential_suspended", wantWrites: 1},
		{name: "target priority edited", editTarget: true, wantAction: "credential_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			en, _, _ := semanticsEngine(t)
			en.host = f.host
			route := f.selectedCodex("single-key-two")
			rule, err := en.SaveRule(t.Context(), Rule{
				Name: "offline route check", Enabled: true, TargetScope: "single", TargetAuthIndex: route.index,
				ObjectTypes: []string{objectProvider}, Action: disableCredential,
				RunConfig: RunConfig{AuthID: route.id, Provider: route.executor, Models: []string{"alias"}, Samples: 1,
					QuestionID: "logic-candy", Judge: Judge{Mode: "deterministic"}},
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			batch, err := en.dispatchRule(t.Context(), rule.ID, rule.Revision, false)
			if err != nil || batch.Count != 1 || batch.Skipped != 0 {
				t.Fatalf("scope dispatch: %v, %v", batch, err)
			}
			task := en.nextRunnableLocked()
			if task == nil || task.frozen.ManagedProbe == nil {
				t.Fatal("expected one managed provider probe")
			}
			f.mu.Lock()
			keys := configList(f.groups["codex"][0]["keys"])
			if tc.editTarget {
				keys[1]["priority"] = json.Number("7")
			} else {
				keys[0]["priority"] = json.Number("7")
			}
			f.mu.Unlock()
			en.executeTask(task)
			run, err := en.Run(task.id)
			if err != nil || run.Status != "completed" || len(run.Samples) != 1 || run.Samples[0].QualityVerdict != "incorrect" ||
				run.Samples[0].Evidence.ConditionsChanged || run.ActionStatus != tc.wantAction || f.calls != 1 || f.writes != tc.wantWrites {
				t.Fatalf("run=%+v calls=%d writes=%d err=%v", run, f.calls, f.writes, err)
			}
		})
	}
}
