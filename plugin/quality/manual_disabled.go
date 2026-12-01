package quality

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// The host verifies the selected disabled entry and returns only its public
// model names and a secret-free snapshot. It must not enable the entry.
type manualProbeHost interface {
	manualProbeTarget(context.Context, Target) (Target, CredentialSnapshot)
	manualProbeDirectoryTargets(context.Context, []Target)
}

type manualProbeRead struct {
	target   Target
	snapshot CredentialSnapshot
}

func (f Frozen) manualDisabledProbe() bool {
	return f.RuleID == "" && f.ManagedProbe != nil && f.ManagedProbe.Disabled && f.ManualProbeDisposition != "" && f.ManualPolicyActionID == ""
}

func sameManualProbeSnapshot(current, expected CredentialSnapshot) bool {
	if !current.Disabled || !expected.Disabled {
		return false
	}
	if expected.ProviderMechanism != "" {
		return sameSnapshot(current, expected)
	}
	if current.ManualRouteFingerprint != expected.ManualRouteFingerprint || !sameCredentialEntry(current, expected) {
		return false
	}
	if current.AccountFingerprint != "" || expected.AccountFingerprint != "" {
		return current.AccountFingerprint == expected.AccountFingerprint
	}
	return expected.Fingerprint != "" && current.Fingerprint == expected.Fingerprint
}

func (en *Engine) manualProbeDispositionLocked(id string) string {
	// A subsequent enable, disable or new handling source invalidates a queued
	// probe even if CPA later presents the same disabled entry again.
	return fingerprint(en.managed[id])
}

func (en *Engine) manualProbeGuardLocked(c RunConfig, t Target) error {
	if t.QualityPaused || t.RetainedPause || en.localPause(c) != "" {
		return errors.New("blocked: credential quality pause awaits manual release")
	}
	if hold := en.loginWaitLocked(c); hold != nil {
		code, reason := hold.reason()
		return rejectScope("blocked: "+reason, code, reason)
	}
	disabled := t.ManualDisabled && (t.RuntimeStatus == "disabled" || t.RuntimeStatus == "active")
	if !disabled || !t.identityVerified || t.identityConflict || t.AuthID == "" || t.AuthIndex == "" || t.Provider == "" || objectType(t) == objectUnknown {
		return errors.New("blocked: 无法核实停用测试对象的来源、标识与状态。")
	}
	if slices.Contains(t.Reasons, "native_cooldown") {
		return errors.New("blocked: CPA 正在冷却此凭证。冷却结束后，点击「刷新」再测试。")
	}
	for _, reason := range t.Reasons {
		if reason == "operator_disabled" || reason == "manual_disabled" ||
			t.IsProvider && (reason == "provider_group_disabled" || reason == "provider_models_excluded") {
			continue
		}
		if reason == "native_unavailable" {
			return errors.New("blocked: CPA 将此凭证标记为暂不可用。请在 CPA 凭证详情中查看运行状态，恢复后点击「刷新」。")
		}
		if reason == "handling_state_unverified" && t.HandlingStateReason != "" {
			return errors.New("blocked: " + t.HandlingStateReason)
		}
		return errors.New("blocked: " + runtimeSkip(t).Reason)
	}
	if t.IsProvider {
		if err := providerBindingProblem(t); err != nil {
			return err
		}
	}
	d := en.managed[t.AuthID]
	current := CredentialDisposition{AuthID: t.AuthID, Snapshot: CredentialSnapshot{ProviderGroupID: t.ProviderGroupID}}
	if en.credentialWriteInFlightLocked(&current) || groupTargetBlocked(en.managed, t) {
		return errors.New("blocked: 凭证或所在组存在待核对的写入。")
	}
	if activeDisposition(d) && (d.State != "disabled" || !ordinaryDisposition(d) || d.Operation != "" && d.Operation != disableCredential) {
		return errors.New("blocked: 凭证处置尚未确认停用。")
	}
	return nil
}

// Called with the engine lock held. Authority reads release it, then the
// caller works only with the selected entry while its handling is unchanged.
func (en *Engine) readManualProbeLocked(ctx context.Context, c RunConfig, t Target) (manualProbeRead, error) {
	if err := en.manualProbeGuardLocked(c, t); err != nil {
		return manualProbeRead{}, err
	}
	host, ok := en.host.(manualProbeHost)
	if !ok || !en.Capabilities().ManagementSession {
		return manualProbeRead{}, errors.New("management_session_required: 停用对象的手动测试需要已验证的 CPA 管理连接。")
	}
	probe, err := admissionReadLocked(en, ctx, c, nil, func() (manualProbeRead, error) {
		target, snapshot := host.manualProbeTarget(ctx, t)
		if err := ctx.Err(); err != nil {
			return manualProbeRead{}, err
		}
		if target.ManualProbeReason != "" {
			return manualProbeRead{}, fmt.Errorf("blocked: %s", target.ManualProbeReason)
		}
		if !snapshot.Disabled || snapshot.AuthID != t.AuthID || snapshot.AuthIndex != t.AuthIndex || snapshot.Provider != t.Provider ||
			snapshot.Name == "" || snapshot.Fingerprint == "" || (snapshot.ProviderMechanism != "") != t.IsProvider {
			return manualProbeRead{}, errors.New("blocked: 当前凭证与所选停用对象不一致。")
		}
		if t.IsProvider && len(target.ManualProbeModels) == 0 {
			return manualProbeRead{}, errors.New("blocked: 此停用供应商未提供可核实的模型映射。")
		}
		return manualProbeRead{target, snapshot}, nil
	})
	if err != nil {
		return manualProbeRead{}, err
	}
	if err := en.manualProbeGuardLocked(c, t); err != nil {
		return manualProbeRead{}, err
	}
	if d := en.managed[t.AuthID]; activeDisposition(d) && !sameCredentialEntry(probe.snapshot, d.Snapshot) {
		return manualProbeRead{}, errors.New("blocked: 当前凭证与已有停用记录的身份不一致。")
	}
	return probe, nil
}

func (en *Engine) projectManualProbeLocked(ctx context.Context, c RunConfig, targets []Target, index int, expected *CredentialSnapshot) ([]Target, *CredentialSnapshot, error) {
	probe, err := en.readManualProbeLocked(ctx, c, targets[index])
	if err != nil {
		if expected != nil && strings.HasPrefix(err.Error(), "conflict:") {
			return nil, nil, fmt.Errorf("blocked: %w", err)
		}
		return nil, nil, err
	}
	if expected != nil && !sameManualProbeSnapshot(probe.snapshot, *expected) {
		return nil, nil, errors.New("blocked: 手动测试开始后，停用凭证的绑定或配置已变化。")
	}
	models := probe.target.ManualProbeModels
	for _, model := range c.Models {
		if len(models) == 0 && !validUpstreamModelID(model) {
			return nil, nil, errors.New("invalid_request: 请输入有效的上游模型 ID。")
		}
		if len(models) > 0 && !slices.Contains(models, model) {
			return nil, nil, fmt.Errorf("blocked: 停用对象未提供所选模型 %s。", model)
		}
	}
	// This projection is private to one manual request. The real target, the
	// directory and CPA's disabled state always keep their original values.
	current := slices.Clone(targets)
	t := &current[index]
	t.ManualDisabled, t.EffectiveAvailable, t.RuntimeStatus = false, true, "active"
	t.Models = c.Models
	return current, &probe.snapshot, nil
}

func (en *Engine) describeManualProbe(t *Target) {
	t.ManualProbeAvailable = false
	if !disabledObject(*t) {
		return
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	if err := en.manualProbeGuardLocked(RunConfig{AuthID: t.AuthID, Provider: t.Provider}, *t); err != nil {
		t.ManualProbeReason = scrubError(err)
		return
	}
	_, ok := en.host.(manualProbeHost)
	if !ok || !en.Capabilities().ManagementSession {
		t.ManualProbeReason = "停用对象的手动测试需要已验证的 CPA 管理连接。"
		return
	}
	if t.ManualProbeReason != "" {
		return
	}
	if t.IsProvider && len(t.ManualProbeModels) == 0 {
		t.ManualProbeReason = "此停用供应商未提供可核实的模型映射。"
		return
	}
	t.ManualProbeAvailable = true
}
