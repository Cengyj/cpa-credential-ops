package quality

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/MoeForge/moego/json"
)

const (
	persistentModel  = "gpt-6.3-astra"
	persistentEffort = "persistent"
)

// A present nil value means the exact catalog model has no thinking support.
// Missing model keys mean its capability is unknown; an empty object remains a
// non-nil configured support object, as it does in CPA.
type thinkingOptions struct {
	Levels         []string `json:"levels,omitempty"`
	Modes          []string `json:"modes,omitempty"`
	ZeroAllowed    bool     `json:"zero_allowed,omitempty"`
	DynamicAllowed bool     `json:"dynamic_allowed,omitempty"`
	Min            int      `json:"min,omitempty"`
	Max            int      `json:"max,omitempty"`
}

func normalizedThinkingOptions(options *thinkingOptions, wire string) *thinkingOptions {
	if options == nil {
		return nil
	}
	out := *options
	out.Levels = nil
	out.Modes = nil
	// Modes are separate from ordered effort levels. Never publish arbitrary
	// route-local values or infer a mode from a level with the same name.
	if wire == persistentModel {
		for _, mode := range options.Modes {
			if strings.EqualFold(strings.TrimSpace(mode), persistentEffort) {
				out.Modes = []string{persistentEffort}
				break
			}
		}
	}
	seen := map[string]bool{}
	for _, value := range options.Levels {
		level := strings.ToLower(strings.TrimSpace(value))
		if level == "" {
			continue
		}
		switch level {
		case "none":
			out.ZeroAllowed = true
		case "auto":
			out.DynamicAllowed = true
		}
		if !seen[level] {
			out.Levels = append(out.Levels, level)
			seen[level] = true
		}
	}
	return &out
}

// Keep only the capability projection from authenticated route configuration.
// Names and secrets are never copied into the public reasoning map.
func addConfiguredReasoning(target *Target, route providerRoute) {
	models := configList(route.effective("models"))
	if route.family != "codex" || !target.identityVerified || target.identityConflict {
		return
	}
	if len(models) == 0 {
		if route.family == "codex" && route.configModelsKnown {
			target.reasoningModelIDs = make(map[string]string, len(target.Models))
			for _, id := range target.Models {
				target.reasoningModelIDs[id] = route.wireModel(id)
			}
		}
		return
	}
	byAlias := map[string]providerObject{}
	ambiguous := map[string]bool{}
	for _, model := range models {
		wire := configText(model["name"])
		alias := configText(model["alias"])
		if alias == "" {
			alias = wire
		}
		alias = strings.ToLower(alias)
		if previous, exists := byAlias[alias]; exists {
			if !strings.EqualFold(configText(previous["name"]), wire) {
				ambiguous[alias] = true
			}
			// CPA keeps the first capability for an identical upstream name.
			continue
		}
		byAlias[alias] = model
	}

	reasoning := make(map[string]*thinkingOptions)
	target.reasoningModelIDs = make(map[string]string)
	for _, id := range target.Models {
		alias := id
		if route.prefix != "" {
			alias = strings.TrimPrefix(alias, route.prefix+"/")
		}
		alias = strings.ToLower(alias)
		model := byAlias[alias]
		wire := route.wireModel(id)
		if wire == "" || model == nil || ambiguous[alias] {
			continue
		}
		if raw := model["thinking"]; raw != nil {
			encoded, err := json.Marshal(raw)
			var options thinkingOptions
			if err == nil && json.Unmarshal(encoded, &options) == nil {
				normalized := normalizedThinkingOptions(&options, wire)
				safe := true
				for _, level := range slices.Concat(options.Levels, normalized.Levels, normalized.Modes) {
					if route.sensitiveText(level) {
						safe = false
						break
					}
				}
				if safe {
					reasoning[id] = normalized
				}
			}
			continue
		}
		target.reasoningModelIDs[id] = wire
	}
	target.Reasoning = reasoning
}

// Verify the selected route from the current inventory, never the display
// cache or a capability supplied by the caller. Called without the engine lock.
func (en *Engine) verifyPersistent(ctx context.Context, c RunConfig, targets []Target) error {
	if c.Parameters.ReasoningEffort != persistentEffort {
		return nil
	}
	for _, target := range targets {
		if target.AuthID != c.AuthID || target.Provider != "codex" || target.AuthIndex == "" ||
			!target.identityVerified || target.identityConflict || objectType(target) == objectUnknown {
			continue
		}
		// Disabled default routes have no registered models. The pinned
		// manual probe checks exclusions and prefixes before every request.
		if target.manualDefaultModels == nil && !contains(target.Models, persistentModel) {
			break
		}
		if h, ok := en.host.(*NativeHost); ok && h.Management != nil && h.Management.ready() {
			selected := []Target{target}
			selected[0].Models = []string{persistentModel}
			h.Management.addModelReasoning(ctx, selected)
			target = selected[0]
		}
		reasoning, _ := target.Reasoning.(map[string]*thinkingOptions)
		if support := reasoning[persistentModel]; support != nil && contains(support.Modes, persistentEffort) {
			return nil
		}
		break
	}
	return fmt.Errorf("blocked: 当前 Codex 目录未确认 GPT-6.3-Astra 支持持续工作（Persistent），请刷新后重新选择。")
}
