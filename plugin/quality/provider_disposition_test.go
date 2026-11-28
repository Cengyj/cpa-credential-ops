package quality

import (
	"context"
	"errors"
	"testing"
)

type groupPolicyFixture struct {
	Host
	snapshots map[string]CredentialSnapshot
	writes    []bool
	deletes   []string
	writeErr  error
}

func (h *groupPolicyFixture) Capabilities() HostCapabilities {
	return HostCapabilities{CredentialManagement: true, ManagementSession: true}
}
func (h *groupPolicyFixture) Targets(ctx context.Context) ([]Target, error) {
	var result []Target
	for _, s := range h.snapshots {
		target := scopedTarget(s.AuthID, "alias")
		target.IsProvider, target.ProviderGroupID, target.AuthIndex, target.Provider = true, s.ProviderGroupID, s.AuthIndex, s.Provider
		target.identityVerified, target.EffectiveAvailable = true, !s.Disabled
		target.ManualDisabled = s.Disabled
		target.ProviderDisableUnit, target.ProviderFamily = "group", "codex"
		if s.ProviderMechanism == "excluded_models" {
			target.ProviderDisableUnit = "route"
		}
		if s.Disabled {
			target.RuntimeStatus = "disabled"
		}
		result = append(result, target)
	}
	return result, nil
}
func (h *groupPolicyFixture) CredentialSnapshot(ctx context.Context, id, index string) (CredentialSnapshot, error) {
	s := h.snapshots[id]
	if s.AuthIndex != index || id == "" {
		return CredentialSnapshot{}, errors.New("route changed")
	}
	return s, nil
}
func (h *groupPolicyFixture) SetCredentialDisabled(ctx context.Context, s CredentialSnapshot, disabled bool) (CredentialSnapshot, error) {
	if h.writeErr != nil {
		return CredentialSnapshot{}, h.writeErr
	}
	h.writes = append(h.writes, disabled)
	for id, entry := range h.snapshots {
		if id == s.AuthID || s.ProviderMechanism == "group_disabled" && entry.ProviderGroupID == s.ProviderGroupID {
			entry.Disabled = disabled
			h.snapshots[id] = entry
		}
	}
	return h.snapshots[s.AuthID], nil
}
func (h *groupPolicyFixture) DeleteCredential(_ context.Context, s CredentialSnapshot) error {
	if h.writeErr != nil {
		return h.writeErr
	}
	if s.ProviderMechanism != "excluded_models" {
		panic("whole-group deletion")
	}
	h.deletes = append(h.deletes, s.AuthID)
	delete(h.snapshots, s.AuthID)
	return nil
}

func TestLegacyGroupCannotWriteWithOldAuthorization(t *testing.T) {
	for _, action := range []string{disableCredential, deleteCredential} {
		t.Run(action, func(t *testing.T) {
			en, host, rule := retainedProviderGroup(t)
			en.managed = make(map[string]*CredentialDisposition)
			rule.Action = action
			for id, snapshot := range host.snapshots {
				snapshot.Disabled = false
				host.snapshots[id] = snapshot
			}
			run := providerGroupRun(en, rule, host.snapshots["a"], "incorrect", "batch")
			providerGroupRun(en, rule, host.snapshots["b"], "incorrect", "batch")
			decideProviderTestRun(en, rule, run)
			if len(host.writes) != 0 || len(host.deletes) != 0 || len(en.managed) != 0 || en.runs[run.ID].ActionStatus != "observe_only" {
				t.Fatal("historical group obtained mutation authority")
			}
		})
	}
}

func TestRuleScopeRetainsProviderAndOAuthBlockers(t *testing.T) {
	for _, kind := range []string{objectProvider, objectOAuth} {
		for _, tc := range []struct {
			name, code string
			setup      func(*Target) *CredentialDisposition
		}{
			{"other owner without probe capability", "manual_disabled", func(t *Target) *CredentialDisposition {
				return &CredentialDisposition{AuthID: t.AuthID, RuleID: "another", State: "disabled"}
			}},
			{"unconfirmed write", "handling_blocked", func(t *Target) *CredentialDisposition {
				return &CredentialDisposition{AuthID: t.AuthID, State: "attention"}
			}},
			{"independent pause", "quality_paused", func(t *Target) *CredentialDisposition { t.RetainedPause = true; return nil }},
			{"identity conflict", "identity_conflict", func(t *Target) *CredentialDisposition { t.identityConflict = true; return nil }},
		} {
			t.Run(kind+"/"+tc.name, func(t *testing.T) {
				target := scopedTarget("subject", "a", "b")
				target.IsProvider = kind == objectProvider
				target.ManualDisabled, target.RuntimeStatus, target.EffectiveAvailable = true, "disabled", false
				if target.IsProvider {
					target.Provider, target.ProviderFamily = "codex", "codex"
					target.ProviderGroupID, target.ProviderDisableUnit = "group", "group"
				}
				d := tc.setup(&target)
				en, host, base := scopeFixture(t, target)
				r := *base
				r.ID, r.Revision = "", 0
				r.ObjectTypes = []string{kind}
				r.TargetScope = scopeAllCredentials
				ctx := context.Background()
				saved, err := en.saveRule(ctx, r, false, "start")
				if err != nil {
					t.Fatal(err)
				}
				if d != nil {
					en.managed = map[string]*CredentialDisposition{target.AuthID: d}
				}
				preview, err := en.previewRuleScope(ctx, *saved)
				if err != nil || preview.Count != 0 || preview.Skipped != 1 || len(preview.SkipDetails) != 1 || preview.SkipDetails[0].Code != tc.code {
					t.Fatal(preview, err)
				}
				for _, scheduled := range []bool{false, true} {
					receipt, err := en.dispatchRule(ctx, saved.ID, saved.Revision, scheduled)
					if err != nil || receipt.Count != 0 || receipt.Skipped != 1 || receipt.SkipDetails[0].Code != tc.code || en.nextRunnableLocked() != nil || host.executeCalls != 0 {
						t.Fatal(receipt, err)
					}
				}
			})
		}
	}
}
