package quality

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type disabledManualTestHost struct {
	*lifecycleHost
	current         CredentialSnapshot
	models          []string
	reason          string
	reads, listings int
	duringRead      func()
}

func (h *disabledManualTestHost) Capabilities() HostCapabilities {
	return HostCapabilities{ManagementSession: true}
}

func (h *disabledManualTestHost) manualProbeDirectoryTargets(_ context.Context, items []Target) {
	h.listings++
	for i := range items {
		items[i].ManualProbeModels, items[i].ManualProbeReason = h.models, h.reason
	}
}

func (h *disabledManualTestHost) manualProbeTarget(_ context.Context, t Target) (Target, CredentialSnapshot) {
	h.reads++
	if h.duringRead != nil {
		h.duringRead()
	}
	t.ManualProbeModels, t.ManualProbeReason = h.models, h.reason
	return t, h.current
}

func disabledManualFixture(t *testing.T) (*Engine, *disabledManualTestHost, RunConfig) {
	t.Helper()
	en, base := lifeFixture(t)
	target := &base.target
	target.ObjectType, target.AuthIndex, target.Provider = objectOAuth, "index-a", "codex"
	target.Models, target.Reasons = []string{}, []string{"operator_disabled"}
	target.identityVerified, target.ManualDisabled = true, true
	target.EffectiveAvailable, target.RuntimeStatus = false, "disabled"
	h := &disabledManualTestHost{lifecycleHost: base, current: CredentialSnapshot{AuthID: target.AuthID, AuthIndex: target.AuthIndex, Name: "file-a.json", Provider: target.Provider,
		Disabled: true, Fingerprint: "offline-file", AccountFingerprint: "offline-account", ManualRouteFingerprint: "offline-route"}}
	en.host = h
	c := lifeConfig()
	c.Provider, c.ExpectedObjectType, c.ExpectedAuthIndex, c.Judge.Mode = target.Provider, target.ObjectType, target.AuthIndex, "manual"
	return en, h, c
}

func TestManualDisabledDirectoryAndExecutionKeepBusinessState(t *testing.T) {
	for _, source := range []string{"administrator", "wrong answer", "upstream error"} {
		t.Run(source, func(t *testing.T) {
			en, h, c := disabledManualFixture(t)
			var owner *CredentialDisposition
			if source != "administrator" {
				owner = &CredentialDisposition{AuthID: c.AuthID, ActionID: "original", RuleID: "rule", Operation: disableCredential, State: "disabled", Snapshot: h.current}
				if source == "upstream error" {
					owner.UpstreamCondition = "unauthorized"
				}
				en.managed = map[string]*CredentialDisposition{c.AuthID: owner}
			}
			res := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodGet, Path: "/v0/management/plugins/credential-ops/targets"})
			item := ojson.GetBytes(res.Body, "items.0")
			if res.StatusCode != http.StatusOK || !item.Get("manual_probe_available").Bool() || !item.Get("manual_disabled").Bool() || item.Get("effective_available").Bool() ||
				!item.Get("models").IsArray() || len(item.Get("models").Array()) != 0 || h.reads != 0 || h.listings != 1 {
				t.Fatal("directory changed CPA availability or used per-entry authority reads", string(res.Body), h.reads)
			}
			c.Samples, c.IdempotencyKey = 2, "one-manual-probe"
			run, err := en.Submit(t.Context(), c)
			if err != nil || !run.Config.manualDisabledProbe() || run.Source != "manual_test" || run.Config.SubjectIndex != h.current.AuthIndex {
				t.Fatal("manual test did not freeze the selected disabled credential", err)
			}
			same, err := en.Submit(t.Context(), c)
			if err != nil || same.ID != run.ID || len(en.queue) != 1 || h.reads != 1 {
				t.Fatal("duplicate request resubmitted or re-read a frozen test", err)
			}
			en.execute(<-en.queue)
			stored, err := en.Run(run.ID)
			if err != nil || stored.Status != "completed" || stored.ActionStatus != "not_applicable" || len(stored.Samples) != 2 ||
				len(h.calls) != 2 || h.reads != 3 || h.pauses != 0 || !h.target.ManualDisabled || h.target.EffectiveAvailable || en.managed[c.AuthID] != owner {
				t.Fatal("manual execution changed credential state, owner, or call count", err, stored, h.reads)
			}
			for _, call := range h.calls {
				if call.Source != "manual_test" || call.ObjectType != objectOAuth || call.AuthID != c.AuthID || call.Model != c.Models[0] || call.ManagedProbe == nil || !sameManualProbeSnapshot(*call.ManagedProbe, h.current) {
					t.Fatal("manual execution lost its frozen binding", call)
				}
			}
		})
	}
}

func TestManualDisabledBlocksChangedOrUncertainSelections(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Engine, *disabledManualTestHost, RunConfig)
	}{
		{"newly enabled", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) {
			h.target.ManualDisabled, h.target.RuntimeStatus, h.current.Disabled = false, "active", false
		}},
		{"account replaced", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) { h.current.AccountFingerprint = "different" }},
		{"index changed", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) { h.target.AuthIndex = "different" }},
		{"route changed", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) {
			h.current.ManualRouteFingerprint = "different"
		}},
		{"object origin changed", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) { h.target.ObjectType = objectUnknown }},
		{"new handling owner", func(en *Engine, h *disabledManualTestHost, c RunConfig) {
			en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, ActionID: "new", Operation: disableCredential, State: "disabled", Snapshot: h.current}}
		}},
		{"uncertain write", func(en *Engine, _ *disabledManualTestHost, c RunConfig) {
			en.credentialWrites = map[string]CredentialDisposition{"current": {AuthID: c.AuthID}}
		}},
		{"orphaned independent quality pause", func(en *Engine, _ *disabledManualTestHost, c RunConfig) {
			en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, State: "disabled", Operation: "pause_credential"}}
		}},
		{"native cooldown", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) {
			h.target.Reasons = append(h.target.Reasons, "native_cooldown")
		}},
		{"native unavailable", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) {
			h.target.Reasons = append(h.target.Reasons, "native_unavailable")
		}},
		{"host cannot identify protocol", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) { h.reason = "无法核实上游协议" }},
		{"model removed", func(_ *Engine, h *disabledManualTestHost, _ RunConfig) { h.models = []string{"other-model"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			en, h, c := disabledManualFixture(t)
			c.Samples = 2
			run, err := en.Submit(t.Context(), c)
			if err != nil {
				t.Fatal(err)
			}
			h.execute = func(context.Context, Execution) Sample {
				tc.change(en, h, c)
				return Sample{ExecutionStatus: "completed", Output: "first"}
			}
			en.execute(<-en.queue)
			result, err := en.Run(run.ID)
			if err != nil || result.Status != "blocked" || len(result.Samples) != 1 || result.Samples[0].Output != "first" || len(h.calls) != 1 || h.pauses != 0 {
				t.Fatal("a state change did not stop before the next sample", err, result)
			}
		})
	}
}

func TestManualDisabledRuntimeRestrictionReason(t *testing.T) {
	for _, tc := range []struct {
		reasons []string
		want    string
	}{
		{[]string{"operator_disabled", "native_unavailable"}, "暂不可用"},
		{[]string{"operator_disabled", "native_unavailable", "native_cooldown"}, "正在冷却"},
	} {
		en, h, c := disabledManualFixture(t)
		h.target.Reasons = tc.reasons
		en.describeManualProbe(&h.target)
		if h.target.ManualProbeAvailable || !strings.Contains(h.target.ManualProbeReason, tc.want) {
			t.Fatalf("directory reason = %q", h.target.ManualProbeReason)
		}
		_, err := en.Submit(t.Context(), c)
		if err == nil || !strings.Contains(err.Error(), tc.want) || len(h.calls) != 0 || len(en.queue) != 0 {
			t.Fatalf("submit reason = %v", err)
		}
	}
}

func TestManualDisabledAdmissionRejectsBeforeCreatingTask(t *testing.T) {
	for _, mode := range []string{"uncertain receipt", "quality pause", "unknown origin", "another entry", "unsupported route", "unknown model", "invalid typed ID", "change during verification"} {
		t.Run(mode, func(t *testing.T) {
			en, h, c := disabledManualFixture(t)
			status := http.StatusConflict
			switch mode {
			case "uncertain receipt":
				en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, State: "attention", Operation: disableCredential}}
			case "quality pause":
				h.target.QualityPaused = true
			case "unknown origin":
				h.target.identityVerified = false
			case "another entry":
				former := h.current
				former.Name = "other-file"
				en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, State: "disabled", Operation: disableCredential, Snapshot: former}}
			case "unsupported route":
				h.reason = "unsupported protocol"
			case "unknown model":
				h.models = []string{"declared"}
			case "invalid typed ID":
				c.Models, status = []string{" model-id "}, http.StatusBadRequest
			case "change during verification":
				h.duringRead = func() {
					en.mu.Lock()
					defer en.mu.Unlock()
					en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, State: "disable_pending"}}
				}
			}
			body, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			res := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodPost, Path: "/v0/management/plugins/credential-ops/runs", Body: body})
			if res.StatusCode != status || len(en.runs) != 0 || len(en.queue) != 0 || len(h.calls) != 0 {
				t.Fatalf("unsafe manual admission returned %d: %s", res.StatusCode, res.Body)
			}
		})
	}
}

func TestQueuedEnabledManualCannotStartProbingDisabledTarget(t *testing.T) {
	en, h, c := disabledManualFixture(t)
	h.target.ManualDisabled, h.target.EffectiveAvailable, h.target.RuntimeStatus = false, true, "active"
	h.target.Reasons, h.target.Models, h.current.Disabled = nil, c.Models, false
	run, err := en.Submit(t.Context(), c)
	if err != nil || run.Config.ManagedProbe != nil {
		t.Fatal("enabled manual test did not bind its normal route", err)
	}
	h.target.ManualDisabled, h.target.EffectiveAvailable, h.target.RuntimeStatus = true, false, "disabled"
	h.target.Reasons, h.target.Models, h.current.Disabled = []string{"operator_disabled"}, nil, true
	en.execute(<-en.queue)
	result, err := en.Run(run.ID)
	if err != nil || result.Status != "blocked" || len(h.calls) != 0 || h.reads != 0 || result.Config.ManagedProbe != nil {
		t.Fatal("an already queued native test was silently converted to a disabled probe", err, result)
	}
}

func TestManualDisabledHandlingChangeDuringSampleVerification(t *testing.T) {
	en, h, c := disabledManualFixture(t)
	run, err := en.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	h.duringRead = func() {
		en.mu.Lock()
		defer en.mu.Unlock()
		en.managed = map[string]*CredentialDisposition{c.AuthID: {AuthID: c.AuthID, State: "delete_pending"}}
	}
	en.execute(<-en.queue)
	result, err := en.Run(run.ID)
	if err != nil || result.Status != "blocked" || len(result.Samples) != 0 || len(h.calls) != 0 {
		t.Fatal("an in-flight change to handling did not block the accepted test", err, result)
	}
}
