package quality

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
	"golang.org/x/net/http/httpguts"
)

// A manual probe names an upstream model on one verified credential. No part of
// its URL, proxy or authentication can be supplied by the evaluation request.
func validUpstreamModelID(model string) bool {
	return model != "" && len(model) <= 256 && utf8.ValidString(model) && strings.TrimSpace(model) == model &&
		strings.IndexFunc(model, unicode.IsControl) < 0
}

type providerDefaultModelFilter struct {
	prefix      string
	forcePrefix bool
	excluded    []string
}

func (h *NativeHost) manualProbeDirectoryTargets(ctx context.Context, targets []Target) {
	var defaults []string
	var loaded bool
	for i := range targets {
		t := &targets[i]
		if !t.ManualDisabled {
			continue
		}
		if !t.identityVerified || t.identityConflict || t.AuthID == "" || t.AuthIndex == "" {
			t.ManualProbeReason = "无法核实此停用对象的唯一身份和索引。"
			continue
		}
		switch objectType(*t) {
		case objectOAuth:
			t.ManualProbeReason = unsupportedManualFileProvider(t.Provider)
			if t.ManualProbeReason == "" && t.catalogVerified {
				t.ManualProbeModels = append([]string(nil), t.Models...)
			}
		case objectProvider:
			if f := t.manualDefaultModels; f != nil {
				if !loaded {
					defaults, _ = h.codexDefaultModelIDs(ctx)
					loaded = true
				}
				r := providerRoute{prefix: f.prefix, forcePrefix: f.forcePrefix, mapping: map[string]string{}}
				for _, model := range defaults {
					excluded := false
					for _, pattern := range f.excluded {
						if matchesProviderPattern(model, pattern) {
							excluded = true
							break
						}
					}
					if !excluded {
						r.mapping[model] = model
					}
				}
				t.ManualProbeModels = r.models()
				if len(t.ManualProbeModels) == 0 {
					t.ManualProbeReason = "无法核实当前 Codex 供应商的默认模型目录。"
				}
			} else {
				t.ManualProbeReason = t.ProviderProbeReason
				for _, model := range t.Models {
					if t.providerProbeModels[model] && t.ManualProbeReason == "" {
						t.ManualProbeModels = append(t.ManualProbeModels, model)
					}
				}
				if t.ManualProbeReason == "" && len(t.ManualProbeModels) == 0 {
					t.ManualProbeReason = "未找到可唯一映射的停用 Codex 路由模型。"
				}
			}
		default:
			t.ManualProbeReason = "此对象没有可核实的定向探测通道。"
		}
	}
}

func unsupportedManualFileProvider(provider string) string {
	switch provider {
	case "codex", "openai", "openai-compatibility", "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		return ""
	case "xai", "meta", "antigravity":
		return "该提供方的 CPA 管理通道可能刷新或交换凭证，无法提供只读停用探测。"
	default:
		return "该 OAuth 提供方需要宿主原生协议，当前无法定向测试停用文件。"
	}
}

func (h *NativeHost) manualProbeTarget(ctx context.Context, t Target) (Target, CredentialSnapshot) {
	t.ManualProbeModels, t.ManualProbeReason = nil, ""
	fail := func(reason string) (Target, CredentialSnapshot) {
		t.ManualProbeReason = reason
		return t, CredentialSnapshot{}
	}
	if !t.ManualDisabled || !t.identityVerified || t.identityConflict || t.AuthID == "" || t.AuthIndex == "" {
		return fail("无法核实所选停用对象的唯一身份和索引。")
	}
	if h.Management == nil || !h.Management.ready() {
		return fail("停用对象的定向探测需要已验证的 CPA 管理连接。")
	}
	switch objectType(t) {
	case objectProvider:
		r, err := h.pinnedManualProviderRoute(ctx, t.AuthID, t.AuthIndex)
		if err != nil || !r.disabled || r.executor != t.Provider {
			return fail("无法核实当前停用的 Codex 配置路由或其模型目录。")
		}
		if reason := r.probeReason(); reason != "" {
			return fail(reason)
		}
		for _, model := range r.models() {
			if wire := r.probeModel(model); wire != "" && !r.sensitiveText(model) && !r.sensitiveText(wire) {
				t.ManualProbeModels = append(t.ManualProbeModels, model)
			}
		}
		if len(t.ManualProbeModels) == 0 {
			return fail("未找到可唯一映射的停用 Codex 路由模型。")
		}
		return t, r.snapshot()
	case objectOAuth:
		r, err := h.manualFileRoute(ctx, t.AuthID, t.AuthIndex)
		if err != nil {
			return fail(err.Error())
		}
		if r.snapshot.Provider != t.Provider {
			return fail("CPA 凭证提供方已变化。")
		}
		for model := range r.models {
			t.ManualProbeModels = append(t.ManualProbeModels, model)
		}
		sort.Strings(t.ManualProbeModels)
		return t, r.snapshot
	default:
		return fail("此对象没有可核实的定向探测通道。")
	}
}

// CPA uses the built-in Codex Pro catalog when a configured key has no model
// overrides. Disabled registrations are empty, so use its authenticated
// definition endpoint only after confirming the key, config and runtime.
func (h *NativeHost) pinnedManualProviderRoute(ctx context.Context, id, index string) (providerRoute, error) {
	r, err := h.readPinnedConfiguredRoute(ctx, id, index, true)
	if err != nil || !r.disabled || len(configList(r.effective("models"))) != 0 {
		return r, err
	}
	defaults, err := h.codexDefaultModelIDs(ctx)
	if err != nil {
		return providerRoute{}, err
	}
	for _, id := range defaults {
		if !r.excludesModel(id) {
			r.mapping[id] = id
		}
	}
	r.configModelsKnown = len(r.mapping) != 0
	return r, nil
}

func (h *NativeHost) codexDefaultModelIDs(ctx context.Context) ([]string, error) {
	var catalog struct {
		Channel string `json:"channel"`
		Models  []struct {
			ID string `json:"id"`
		} `json:"models"`
	}
	if err := h.Management.request(ctx, http.MethodGet, "/v8/management/routing/model-definitions/codex", nil, &catalog, 4<<20); err != nil || catalog.Channel != "codex" || len(catalog.Models) == 0 {
		return nil, errors.New("CPA 未能核实此 Codex 路由的默认模型目录。")
	}
	ids := make([]string, 0, len(catalog.Models))
	for _, model := range catalog.Models {
		if validUpstreamModelID(model.ID) {
			ids = append(ids, model.ID)
		}
	}
	return ids, nil
}

type manualFileRoute struct {
	snapshot        CredentialSnapshot
	endpoint, proxy string
	headers         map[string]string
	models, aliases map[string]string
	prefix          string
	data            map[string]any
	responses, kimi bool
}

func (r *manualFileRoute) wireModel(model string) string {
	if !validUpstreamModelID(model) {
		return ""
	}
	if r.models != nil {
		return r.models[model]
	}
	if r.prefix != "" {
		model = strings.TrimPrefix(model, r.prefix+"/")
	}
	return r.resolveFileModel(model)
}

func (r *manualFileRoute) resolveFileModel(model string) string {
	mapped, exists := r.aliases[strings.ToLower(model)]
	if !exists && strings.HasSuffix(model, ")") {
		if pos := strings.LastIndexByte(model, '('); pos > 0 && pos < len(model)-2 {
			mapped, exists = r.aliases[strings.ToLower(model[:pos])]
			if exists && mapped != "" && !strings.HasSuffix(mapped, ")") {
				mapped += model[pos:]
			}
		}
	}
	if exists {
		if mapped == "" {
			return ""
		}
		model = mapped
	}
	// An unregistered OAuth file accepts a literal upstream ID, not a CPA
	// alias from a different credential. The response must confirm this ID.
	if r.kimi {
		return kimiProbeWireModel(model)
	}
	return model
}

func (h *NativeHost) manualFileRoute(ctx context.Context, id, index string) (manualFileRoute, error) {
	var r manualFileRoute
	s, runtime, data, err := h.readCredentialProfile(ctx, id, index, true)
	if err != nil || !s.Disabled || runtime.Unavailable || runtime.NextRetryAfter.After(time.Now()) || runtime.Status != "active" && runtime.Status != "disabled" {
		return r, errors.New("无法核实当前停用的 OAuth 文件、提供方或运行状态。")
	}
	r.snapshot, r.data = s, data
	if err := r.bindEndpoint(runtime.BaseURL); err != nil {
		return r, err
	}
	// The management API can otherwise fall back to an ID token or cookie.
	// An OAuth model probe must be able to bind an actual access token.
	tokenSource := data
	hasAccess := func(m map[string]any) bool {
		return configText(m["access_token"]) != "" || configText(m["accessToken"]) != ""
	}
	if nested, ok := data["token"].(map[string]any); ok && !hasAccess(data) {
		tokenSource = nested
	}
	if !hasAccess(tokenSource) && configText(data["token"]) == "" {
		return r, errors.New("此 OAuth 文件缺少可供管理通道使用的访问令牌。")
	}
	if r.proxy == "" {
		if _, _, err := h.Management.readProviderValue(ctx, "/v8/management/config/requests/proxy-url", &r.proxy); err != nil {
			return r, errors.New("CPA 未能确认此凭证继承的代理配置。")
		}
		if _, err := proxyutil.Parse(r.proxy); err != nil {
			return r, errors.New("CPA 当前的代理地址无效。")
		}
	}
	var catalog pluginapi.HostAuthModelsResponse
	if err := h.call(ctx, "host.auth.models", pluginapi.HostAuthModelsRequest{AuthIndex: index}, &catalog); err != nil || len(catalog.Credentials) != 1 {
		return r, errors.New("无法按固定索引读取此凭证的模型目录。")
	}
	entry := catalog.Credentials[0]
	if entry.ID != id || entry.AuthIndex != index || entry.Provider != s.Provider || len(entry.Models) != 0 && !validCatalogModels(entry.Models) {
		return r, errors.New("CPA 模型目录与所选停用文件的身份不匹配。")
	}
	if err := h.bindManualFileModels(ctx, &r, entry.Models); err != nil {
		return r, err
	}
	r.snapshot.ManualRouteFingerprint = fingerprint([]any{r.endpoint, r.proxy, r.headers, r.models, r.aliases, r.prefix})
	return r, nil
}

func (r *manualFileRoute) bindEndpoint(runtimeBase string) error {
	base := strings.TrimRight(strings.TrimSpace(runtimeBase), "/")
	fileBase := strings.TrimRight(configText(r.data["base_url"]), "/")
	if base != "" && fileBase != "" && base != fileBase {
		return errors.New("CPA 文件与运行时的上游地址不一致。")
	}
	if base == "" {
		base = fileBase
	}
	r.headers = map[string]string{"Authorization": "Bearer $TOKEN$", "Content-Type": "application/json", "Accept": "application/json"}
	path := "/chat/completions"
	switch r.snapshot.Provider {
	case "codex":
		if base == "" {
			base = "https://chatgpt.com/backend-api/codex"
		}
		path, r.responses = "/responses", true
		r.headers["Accept"], r.headers["Originator"], r.headers["User-Agent"] = "text/event-stream", "codex-tui", "codex-tui/0.154.0"
		if account := configText(r.data["account_id"]); account != "" {
			if !httpguts.ValidHeaderFieldValue(account) || strings.Contains(account, "$") {
				return errors.New("此文件的 Codex 账号绑定无效。")
			}
			r.headers["Chatgpt-Account-Id"] = account
		}
	case "openai":
		if base == "" {
			base = "https://api.openai.com/v1"
		}
	case "openai-compatibility":
		if base == "" {
			return errors.New("OpenAI 兼容文件缺少明确配置的上游地址。")
		}
	case "kimi", "kimi-ai", "kimi.ai", "kimi.com":
		// Kimi's stored device identity and domain belong to this credential.
		// Never fall back to a device ID from a user's local CLI installation.
		device := configText(r.data["device_id"])
		if device == "" || !httpguts.ValidHeaderFieldValue(device) || strings.Contains(device, "$") {
			return errors.New("Kimi 定向探测需要凭证已绑定的设备 ID。")
		}
		if base == "" {
			base = "https://api.kimi.com/coding"
			for _, value := range []string{configText(r.data["domain"]), r.snapshot.Provider} {
				value = strings.ToLower(value)
				if value == "ai" || value == "kimi-ai" || value == "kimi.ai" || strings.HasSuffix(value, ".kimi.ai") {
					base = "https://api.kimi.ai/coding"
					break
				}
				if value == "com" || value == "kimi" || value == "kimi.com" || strings.HasSuffix(value, ".kimi.com") {
					break
				}
			}
		}
		if !strings.HasSuffix(base, "/v1") {
			path = "/v1/chat/completions"
		}
		r.kimi = true
		r.headers["X-Msh-Device-Id"], r.headers["X-Msh-Platform"], r.headers["X-Msh-Version"] = device, "Credential Ops", Version
		r.headers["User-Agent"] = "credential-ops/" + Version
	default:
		return errors.New(unsupportedManualFileProvider(r.snapshot.Provider))
	}
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("此 OAuth 文件的上游地址无效。")
	}
	r.endpoint = base + path
	r.proxy = configText(r.data["proxy_url"])
	if _, err := proxyutil.Parse(r.proxy); err != nil {
		return errors.New("此 OAuth 文件的代理地址无效。")
	}
	if raw, exists := r.data["headers"]; exists && raw != nil {
		headers, ok := raw.(map[string]any)
		settings := providerRoute{key: providerObject{"headers": headers}}
		if !ok || !settings.safeHeaders() {
			return errors.New("此文件的自定义请求头需要宿主原生解析。")
		}
		for name, val := range headers {
			canonical := http.CanonicalHeaderKey(name)
			if _, reserved := r.headers[canonical]; reserved || canonical == "Cookie" || canonical == "X-Api-Key" || canonical == "Proxy-Authorization" {
				return errors.New("此文件的自定义认证头需要宿主原生解析。")
			}
			r.headers[canonical] = val.(string)
		}
	}
	return nil
}

// The native Kimi executor removes its public kimi- prefix and the catalog's
// context marker. The coding aliases resolve to two canonical upstream IDs.
func kimiProbeWireModel(model string) string {
	base, suffix, found := strings.Cut(model, "(")
	base = strings.TrimSuffix(strings.ToLower(base), "[1m]")
	switch base {
	case "kimi-k2.8", "k2.8", "kimi-k2.8-code", "k2.8-code", "kimi-k2.8-preview", "k2.8-preview", "kimi-k2.7-code", "k2.7-code", "kimi-for-coding", "for-coding":
		base = "kimi-for-coding"
	case "kimi-k2.7-code-highspeed", "k2.7-code-highspeed", "kimi-for-coding-highspeed", "for-coding-highspeed":
		base = "kimi-for-coding-highspeed"
	default:
		base = strings.TrimPrefix(base, "kimi-")
	}
	if found {
		return base + "(" + suffix
	}
	return base
}

// Explicit file aliases have precedence over the global OAuth channel. When
// the disabled registry is empty an operator can provide an actual wire ID.
func (h *NativeHost) bindManualFileModels(ctx context.Context, r *manualFileRoute, registered []string) error {
	type aliasEntry struct{ Name, Alias string }
	mapEntries := func(entries []aliasEntry) map[string]string {
		aliases := map[string]string{}
		for _, a := range entries {
			if !validUpstreamModelID(a.Alias) || !validUpstreamModelID(a.Name) {
				continue
			}
			key := strings.ToLower(a.Alias)
			if prior, ok := aliases[key]; ok && prior != a.Name {
				aliases[key] = ""
			} else {
				aliases[key] = a.Name
			}
		}
		return aliases
	}
	var global map[string][]aliasEntry
	if _, _, err := h.Management.readProviderValue(ctx, "/v8/management/config/oauth/model-alias", &global); err != nil {
		return errors.New("CPA 未能核实此凭证的 OAuth 模型别名。")
	}
	r.aliases = mapEntries(global[r.snapshot.Provider])
	var local []aliasEntry
	for _, key := range []string{"model_aliases", "model-aliases", "models"} {
		// CPA's file synthesizer combines the alias entries in these three
		// fields. Other elements of "models" are not alias declarations.
		items, _ := r.data[key].([]any)
		for _, value := range items {
			row, ok := value.(map[string]any)
			if !ok {
				continue
			}
			local = append(local, aliasEntry{Name: configText(row["name"]), Alias: configText(row["alias"])})
		}
	}
	for key, wire := range mapEntries(local) {
		r.aliases[key] = wire
	}
	r.prefix = strings.Trim(configText(r.data["prefix"]), "/")
	if len(registered) == 0 {
		return nil
	}
	r.models = make(map[string]string, len(registered))
	for _, model := range registered {
		if !validUpstreamModelID(model) || r.sensitiveText(model) {
			continue
		}
		wire := model
		if r.prefix != "" {
			wire = strings.TrimPrefix(wire, r.prefix+"/")
		}
		wire = r.resolveFileModel(wire)
		if validUpstreamModelID(wire) && !r.sensitiveText(wire) {
			r.models[model] = wire
		}
	}
	if len(r.models) == 0 {
		return errors.New("此 OAuth 文件的已注册模型均无法唯一映射。")
	}
	return nil
}

func (r *manualFileRoute) sensitiveText(text string) bool {
	if text == "" {
		return false
	}
	headers := providerRoute{proxy: r.proxy, key: providerObject{"headers": r.data["headers"]}}
	if headers.sensitiveText(text) {
		return true
	}
	var containsSecret func(map[string]any) bool
	containsSecret = func(values map[string]any) bool {
		for name, value := range values {
			if nested, ok := value.(map[string]any); ok && containsSecret(nested) {
				return true
			}
			key := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
			if strings.Contains(key, "token") || strings.Contains(key, "secret") || strings.Contains(key, "password") ||
				key == "api_key" || key == "apikey" || key == "authorization" || key == "cookie" || key == "account_id" || key == "device_id" {
				if secret, ok := value.(string); ok && secret != "" && strings.Contains(text, secret) {
					return true
				}
			}
		}
		return false
	}
	return containsSecret(r.data)
}

func (r *manualFileRoute) payload(e Execution, wire string) (map[string]any, error) {
	effort, err := wireReasoningEffort(e, wire, r.responses && r.snapshot.Provider == "codex")
	if err != nil {
		return nil, err
	}
	prompt, model := managementProbeText(e.Prompt), managementProbeText(wire)
	var fields map[string]any
	if r.responses {
		instructions := e.System
		if instructions == "" {
			instructions = "Answer the question directly."
		}
		fields = map[string]any{"model": model, "stream": true, "store": false, "max_output_tokens": e.Parameters.MaxTokens,
			"instructions": managementProbeText(instructions), "input": []map[string]any{{"role": "user", "content": []map[string]any{{"type": "input_text", "text": prompt}}}}}
		if effort != "" {
			fields["reasoning"] = map[string]string{"effort": effort}
		}
	} else {
		messages := []map[string]any{}
		if e.System != "" {
			messages = append(messages, map[string]any{"role": "system", "content": managementProbeText(e.System)})
		}
		messages = append(messages, map[string]any{"role": "user", "content": prompt})
		fields = map[string]any{"model": model, "messages": messages, "stream": false, "max_tokens": e.Parameters.MaxTokens}
		if effort != "" {
			switch {
			case !r.kimi:
				fields["reasoning_effort"] = effort
			case effort == "none":
				fields["thinking"] = map[string]string{"type": "disabled"}
			default:
				fields["thinking"] = map[string]string{"type": "enabled", "effort": effort}
			}
		}
	}
	if temp := e.Parameters.Temperature; temp != nil && (!r.kimi ||
		e.Parameters.ReasoningEffort == "none" && *temp == 0.6 || e.Parameters.ReasoningEffort != "none" && *temp == 1) {
		fields["temperature"] = *temp
	}
	return fields, nil
}

func (h *NativeHost) executeManualFileProbe(ctx context.Context, e Execution) (s Sample) {
	start := time.Now()
	s = Sample{Model: e.Model, ExecutionStatus: "failed", QualityVerdict: "unknown", Evidence: Evidence{Path: "cpa_management_probe", Reason: "manual_disabled_credential_probe"}}
	defer func() {
		s.TotalMS = time.Since(start).Milliseconds()
		if ctx.Err() != nil {
			s.ExecutionStatus, s.Output, s.Error = "cancelled", "", "cancelled"
		}
	}()
	expected := e.ManagedProbe
	if h.Management == nil || !h.Management.ready() || !expected.Disabled || e.AuthID != expected.AuthID || e.AuthIndex != expected.AuthIndex || e.Provider != expected.Provider {
		s.Error = "手动探测缺少已验证的管理连接或当前停用凭证绑定。"
		return
	}
	r, err := h.manualFileRoute(ctx, e.AuthID, e.AuthIndex)
	if err != nil || !sameManualProbeSnapshot(r.snapshot, *expected) {
		s.Error = "手动探测前凭证、路由或停用状态已变化。"
		return
	}
	wire := r.wireModel(e.Model)
	if wire == "" || r.sensitiveText(e.Model) || r.sensitiveText(wire) {
		s.Error = "未能核实所选模型的上游 ID。"
		return
	}
	fields, err := r.payload(e, wire)
	if err != nil {
		s.ExecutionStatus, s.Error = "skipped", err.Error()
		return
	}
	raw, err := json.Marshal(fields)
	if err != nil {
		s.Error = "无法构造模型请求。"
		return
	}
	limit := e.ResponseLimit
	if limit < 1024 {
		limit = h.MaxResponseBytes
	}
	if limit < 1024 {
		limit = 262144
	}
	wireLimit := streamTransportLimit(limit)
	request := map[string]any{"auth_index": expected.AuthIndex, "method": "POST", "url": r.endpoint, "header": r.headers, "data": string(raw)}
	// An explicit credential proxy goes through CPA's checked request proxy.
	// With no override CPA selects the current credential/global transport.
	if r.proxy != "" {
		request["proxy_url"] = r.proxy
	}
	capture := h.responseRecorder(e, "management", r.sensitiveText)
	defer capture.attach(&s)
	var response managementProbeResponse
	if err := h.Management.request(ctx, http.MethodPost, "/v8/management/requests/api-call", request, &response, int64(wireLimit)*6+16384); err != nil {
		capture.ReadIncomplete = true
		s.Error = scrubError(err)
		return
	}
	capture.httpBody(response.StatusCode, []byte(response.Body))
	after, err := h.manualFileRoute(ctx, e.AuthID, e.AuthIndex)
	if err != nil || !sameManualProbeSnapshot(after.snapshot, r.snapshot) || after.wireModel(e.Model) != wire {
		capture.Unavailable = "unverified"
		s.Evidence.ConditionsChanged = true
		s.Error = "定向探测期间凭证、路由或停用状态已变化。"
		return
	}
	capture.guards = append(capture.guards, after.sensitiveText)
	s.Evidence.AuthID, s.Evidence.RequestedModel, s.Evidence.PayloadFingerprint = e.AuthID, e.Model, fingerprint(fields)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		s.Error = fmt.Sprintf("upstream HTTP %d", response.StatusCode)
		return
	}
	if len(response.Body) > wireLimit {
		capture.Diagnostic = "响应超过本轮传输上限"
		s.Error = "上游响应超过本轮传输上限。"
		return
	}
	var output, model string
	var usage *Usage
	if r.responses {
		output, model, usage, err = parseManagedResponses(response.Body)
	} else {
		c := newCollector(limit)
		err = c.Completion([]byte(response.Body))
		if err == nil && !c.refusal {
			output, model, usage = c.text.String(), c.model, c.usage
			switch c.finish {
			case "stop":
			case "length":
				err = errResponseTokenLimit
			default:
				err = errors.New("上游没有提供完整回答。")
			}
		}
	}
	capture.parsed(err, model, wire, output)
	limited := errors.Is(err, errResponseTokenLimit)
	if model != wire || !limited && (err != nil || strings.TrimSpace(output) == "") || len(output) > limit {
		s.ExecutionStatus, s.Error = "incomplete", "无法确认上游模型或完整回答。"
		return
	}
	if capture.unsafeAnswer(output) || capture.unsafeAnswer(model) {
		capture.Unavailable = "sensitive"
		s.ExecutionStatus, s.Error = "incomplete", "响应包含敏感凭据信息，已隐藏。"
		return
	}
	s.Output, s.ResponseModel, s.Usage = output, model, usage
	if limited {
		s.ExecutionStatus, s.Reason = "incomplete", errResponseTokenLimit.Error()
		return
	}
	s.ExecutionStatus, s.Evidence.ResolvedModel = "completed", model
	return
}
