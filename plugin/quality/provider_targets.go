package quality

import (
	"regexp"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func isProviderTarget(t Target) bool { return t.IsProvider }

var providerIDSuffix = regexp.MustCompile(`^[0-9a-f]{12}(-[1-9][0-9]*)?$`)

// CPA reserves kind:hash[-collision] IDs for configured routes. Unknown API
// key families must never fall through to a file credential callback.
func providerIDOrigin(id string) (family, executor string) {
	pos := strings.LastIndexByte(id, ':')
	if pos < 0 || !providerIDSuffix.MatchString(id[pos+1:]) {
		return "", ""
	}
	kind := id[:pos]
	if name, ok := strings.CutPrefix(kind, "openai-compatibility:"); ok && name != "" {
		return "openai-compatibility", compatibilityExecutor(name)
	}
	if name, ok := strings.CutSuffix(kind, ":apikey"); ok && name != "" {
		if name == "gemini-interactions" {
			return "interactions", name
		}
		return name, name
	}
	return "", ""
}

func familyOfProviderID(id string) string {
	family, _ := providerIDOrigin(id)
	return family
}

func providerFamily(id, provider string) string {
	family, executor := providerIDOrigin(id)
	if executor == provider {
		return family
	}
	return ""
}

func compatibilityExecutor(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "" || name == "openai-compatibility" {
		return "openai-compatibility"
	}
	if strings.HasPrefix(name, "openai-compatible-") {
		return name
	}
	return "openai-compatible-" + name
}

func configuredTarget(entry pluginapi.HostAuthModels, route providerRoute) Target {
	t := Target{AuthID: entry.ID, AuthIndex: entry.AuthIndex, Provider: entry.Provider, Type: "config_api_key", IsProvider: true, ObjectType: "provider",
		RuntimeStatus: "unknown", Models: []string{}, Reasons: []string{"provider_route_unverified"}, UnsupportedReason: "provider_observation_only"}
	if route.missingIndex && !route.conflict && route.family == "codex" && route.id == entry.ID && route.executor == entry.Provider {
		t.ProviderGroupID = route.groupID
		return t
	}
	if route.conflict || route.family != "" && (route.id != entry.ID || route.index != entry.AuthIndex || route.family != providerFamily(entry.ID, entry.Provider) || route.executor != entry.Provider) {
		t.Reasons = []string{"identity_conflict"}
		t.identityConflict = true
		// Retain a matching configured group for ownership checks without
		// borrowing names, models or capabilities from an ambiguous route.
		if route.id == entry.ID && route.index == entry.AuthIndex && route.executor == entry.Provider {
			t.ProviderGroupID = route.groupID
		}
		return t
	}
	if route.family != "codex" || route.missingIndex {
		return t
	}
	route.bindRegisteredModels(entry.Models)
	t.ProviderName = route.name
	t.ProviderGroupID, t.ProviderDisableUnit = route.groupID, route.unit
	t.ProviderProbeReason = route.probeReason()
	if route.disabled && len(configList(route.effective("models"))) == 0 {
		// Retain only public model filters. Route configuration may contain
		// credentials and must not be retained in a directory projection.
		copyRoute := route
		copyRoute.configModelsKnown = true
		if reason := copyRoute.probeReason(); reason == "" {
			t.manualDefaultModels = &providerDefaultModelFilter{route.prefix, route.forcePrefix, withoutWildcard(configStrings(route.effective("excluded-models")))}
		}
	}
	t.ProviderFamily = route.family
	t.IdentityVersion = route.probeSnapshot().providerIdentityVersion()
	if route.configModelsKnown {
		t.providerProbeModels = make(map[string]bool)
		for _, model := range route.models() {
			t.providerProbeModels[model] = route.wireModel(model) != ""
		}
	}
	t.identityVerified = true
	t.ManualDisabled = route.disabled
	t.catalogVerified = validCatalogModels(entry.Models)
	if t.catalogVerified {
		t.Models = append(t.Models, entry.Models...)
	}
	switch {
	case t.ManualDisabled:
		t.RuntimeStatus, t.Reasons = "disabled", []string{"operator_disabled"}
		if disabled, _ := route.group["disabled"].(bool); disabled {
			t.Reasons = append(t.Reasons, "provider_group_disabled")
		}
		if hasProviderWildcard(configStrings(route.effective("excluded-models"))) {
			t.Reasons = append(t.Reasons, "provider_models_excluded")
		}
		if route.configModelsKnown {
			t.Models, t.catalogVerified = route.models(), true
		}
	case len(t.Models) > 0:
		// Registered routes are dispatched by CPA, which checks runtime
		// restrictions at selection time. The file status API cannot see them.
		t.RuntimeStatus, t.Reasons, t.EffectiveAvailable = "registered", []string{}, true
	default:
		t.Reasons = []string{"provider_models_unavailable"}
	}
	addConfiguredReasoning(&t, route)
	return t
}

func providerPlanProbeReason(t Target, models []string) string {
	if t.ProviderProbeReason != "" || !t.IsProvider {
		return t.ProviderProbeReason
	}
	if t.ProviderFamily != "codex" {
		return "当前只支持 Codex AI 供应商配置的定向探测。"
	}
	for _, model := range models {
		if t.providerProbeModels != nil && !t.providerProbeModels[model] && contains(t.Models, model) {
			return "无法唯一核实所选模型的上游映射。"
		}
	}
	return ""
}

func applyProviderRuntime(t *Target, current pluginapi.HostAuthFileEntry) {
	if current.Status == "" || t.ManualDisabled {
		return
	}
	t.RuntimeStatus = current.Status
	switch {
	case current.Disabled || current.Status == "disabled":
		t.ManualDisabled = true
		t.Reasons = append(t.Reasons, "operator_disabled")
	case current.Unavailable || current.Status != "active":
		t.Reasons = append(t.Reasons, "native_unavailable")
	case current.NextRetryAfter.After(time.Now()):
		t.Reasons = append(t.Reasons, "native_cooldown")
	}
	t.EffectiveAvailable = t.EffectiveAvailable && len(t.Reasons) == 0
}

func markProviderRuntimeUnconfirmed(t *Target) {
	t.EffectiveAvailable = false
	t.identityVerified = false
	t.Reasons = append(t.Reasons, "provider_runtime_unconfirmed")
	t.ProviderProbeReason = "CPA 运行时尚未确认此配置路由。"
}
