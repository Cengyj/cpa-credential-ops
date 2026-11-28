package quality

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestDeleteRuleClearsErrorSourcesWithoutTouchingCPA(t *testing.T) {
	ctx := context.Background()
	f := managementTestFixture(t)
	en := f.engine
	rule := f.rule(t, disableCredential, true, false)
	rule.UpstreamErrorActions = map[string]string{"unauthorized": disableCredential}
	rule, err := en.SaveRule(ctx, *rule, true)
	if err != nil {
		t.Fatal(err)
	}
	f.upstreamStatus = http.StatusUnauthorized
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_suspended" {
		t.Fatal(runs, err)
	}
	other := f.rule(t, "observe_only", true, false)
	c := changes()
	c.dispositions = []*CredentialDisposition{
		{AuthID: "answer-edge", AnswerOwnerRuleID: rule.ID, RuleID: rule.ID, State: "attention"},
		{AuthID: "error-edge", ErrorSource: &CredentialErrorSource{RuleID: rule.ID}, State: "attention"},
		{AuthID: "removed", RuleID: rule.ID, State: "deleted"},
		{AuthID: "unrelated", RuleID: other.ID, State: "disabled"},
	}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	before := f.probes + f.nativeCalls
	body, _ := json.Marshal(map[string]any{"id": rule.ID, "revision": rule.Revision, "idempotency_key": "delete-error-rule"})
	resp := en.Handle(ctx, pluginapi.ManagementRequest{Method: http.MethodDelete, Path: "/v0/management/plugins/model-quality/rules", Body: body})
	var receipt ruleCommandReceipt
	if resp.StatusCode != http.StatusAccepted || json.Unmarshal(resp.Body, &receipt) != nil || receipt.Kind != "delete" {
		t.Fatal(resp.StatusCode, string(resp.Body))
	}
	awaitRuleDeletion(t, en, receipt.Key)
	for _, id := range []string{"one", "answer-edge", "error-edge", "removed"} {
		if err := en.store.Get("meta", dispositionPrefix+id, &CredentialDisposition{}); en.managed[id] != nil || !errors.Is(err, os.ErrNotExist) {
			t.Fatal("retained owned disposition", id, err)
		}
	}
	if en.rules[rule.ID] != nil || en.runs[runs[0].ID] != nil || en.rules[other.ID] == nil || en.managed["unrelated"] == nil || !f.entries["one"].Disabled || len(f.patches) != 1 || f.deletes != 0 || f.probes+f.nativeCalls != before {
		t.Fatal("incomplete or overbroad deletion")
	}
	en.mu.Lock()
	if err := en.load(); err != nil {
		en.mu.Unlock()
		t.Fatal(err)
	}
	en.mu.Unlock()
	if en.managed["one"] != nil || en.runs[runs[0].ID] != nil {
		t.Fatal("deleted source was recovered on restart")
	}
	f.mu.Lock()
	entry := f.entries["one"]
	entry.Disabled, entry.Status = false, "active"
	f.entries["one"] = entry
	f.upstreamStatus = 0
	f.mu.Unlock()
	result, err := en.dispatchRule(ctx, other.ID, other.Revision, false)
	if err != nil || result.Count != 1 {
		t.Fatal("old error owner still blocks the next rule", result, err)
	}
}

func TestDeleteRuleClearsEndedUnknownWriteWithoutReplaying(t *testing.T) {
	f := managementTestFixture(t)
	en := f.engine
	rule := f.rule(t, disableCredential, true, true)
	f.answers["a"], f.statusFailure = "5", true
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_action_uncertain" {
		t.Fatal(runs, err)
	}
	before := f.probes
	if err := en.DeleteRule(t.Context(), rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	if en.managed["one"] != nil || en.runs[runs[0].ID] != nil || len(f.patches) != 1 || f.probes != before || !f.entries["one"].Disabled {
		t.Fatal("deletion retained an ownerless barrier or repeated a write")
	}
	if len(commercialOrphanedHandling(t, en)) != 0 {
		t.Fatal("deleted ordinary action remains actionable")
	}
}

func TestDeleteRuleClearsConfirmedProviderGroupTogether(t *testing.T) {
	en, base, owner := scopeFixture(t)
	h := &groupPolicyFixture{Host: base, snapshots: map[string]CredentialSnapshot{}}
	en.host = h
	members := []string{"route-a", "route-b"}
	c := changes()
	for _, id := range members {
		s := CredentialSnapshot{AuthID: id, ProviderGroupID: "group", ProviderMechanism: "group_disabled", ProviderMembers: members, Disabled: true}
		h.snapshots[id] = s
		c.dispositions = append(c.dispositions, &CredentialDisposition{AuthID: id, RuleID: owner.ID, State: "disabled", ActionID: "shared-action", Snapshot: s})
	}
	now := en.now().Add(-time.Minute)
	c.runs["first"] = &Run{ID: "first", Source: "scheduled_probe", Status: "completed", CompletedAt: &now, Config: Frozen{RuleID: owner.ID}}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	if err := en.DeleteRule(context.Background(), owner.ID, owner.Revision); err != nil {
		t.Fatal(err)
	}
	for _, id := range members {
		if en.managed[id] != nil || !h.snapshots[id].Disabled {
			t.Fatal("partial group cleanup or CPA config was changed", id)
		}
	}
	if len(h.writes) != 0 || len(en.runs) != 0 {
		t.Fatal("group deletion wrote or retained ordinary history")
	}
}
