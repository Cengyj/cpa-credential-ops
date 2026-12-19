package quality

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/proxyutil"
	"golang.org/x/net/http/httpguts"
)

const providerConfigProbe = "provider_config_probe"

func (r providerRoute) safeHeaders() bool {
	headers, _ := r.effective("headers").(map[string]any)
	seen := make(map[string]bool, len(headers))
	for name, raw := range headers {
		value, ok := raw.(string)
		lower := strings.ToLower(name)
		if !ok || seen[lower] || !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) || strings.Contains(value, "$") {
			return false
		}
		switch lower {
		case "host", "forwarded", "proxy-authorization", "proxy-connection", "content-length", "transfer-encoding", "connection", "trailer", "upgrade", "te", "expect":
			return false
		}
		seen[lower] = true
	}
	return true
}

func (r providerRoute) sensitiveText(text string) bool {
	if text == "" {
		return false
	}
	secrets := []string{configText(r.key["api-key"])}
	headers, _ := r.effective("headers").(map[string]any)
	for name, value := range headers {
		raw := configText(value)
		secrets = append(secrets, raw)
		if scheme, v, ok := strings.Cut(raw, " "); ok && (strings.EqualFold(scheme, "Bearer") || strings.EqualFold(scheme, "Basic")) {
			secrets = append(secrets, strings.TrimSpace(v))
		}
		if strings.EqualFold(name, "Cookie") {
			for _, part := range strings.Split(raw, ";") {
				if _, v, ok := strings.Cut(part, "="); ok {
					secrets = append(secrets, strings.TrimSpace(v))
				}
			}
		}
	}
	if u, err := url.Parse(r.proxy); err == nil && u.User != nil {
		password, _ := u.User.Password()
		secrets = append(secrets, r.proxy, u.User.String(), u.User.Username(), password)
	}
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			return true
		}
	}
	return false
}

func (h *NativeHost) executeProvider(ctx context.Context, e Execution) (s Sample) {
	start := time.Now()
	s = Sample{Model: e.Model, ExecutionStatus: "failed", QualityVerdict: "unknown", Evidence: Evidence{Path: providerConfigProbe, Reason: "configuration_pinned_probe"}}
	defer func() {
		s.TotalMS = time.Since(start).Milliseconds()
		if ctx.Err() != nil {
			s.ExecutionStatus = "cancelled"
			s.UpstreamCondition = ""
			s.Error = "cancelled"
		}
	}()
	index := e.AuthIndex
	if index == "" && e.ManagedProbe != nil {
		index = e.ManagedProbe.AuthIndex
	}
	pinRoute := h.pinnedConfiguredRoute
	manualDisabled := e.Source == "manual_test" && e.ManagedProbe != nil
	if manualDisabled {
		if !e.ManagedProbe.Disabled || e.AuthIndex == "" || e.AuthIndex != e.ManagedProbe.AuthIndex {
			s.ExecutionStatus, s.Error = "skipped", "手动探测的停用路由索引未绑定。"
			return
		}
		pinRoute = h.pinnedManualProviderRoute
	}
	r, err := pinRoute(ctx, e.AuthID, index)
	if err != nil || r.family != "codex" || e.Provider != r.executor {
		s.ExecutionStatus = "skipped"
		s.Error = "未能核实所选 Codex 供应商路由。"
		return
	}
	expected := r.probeSnapshot()
	if e.IdentityVersion != "" && e.IdentityVersion != expected.providerIdentityVersion() ||
		e.ManagedProbe != nil && !sameSnapshot(expected, *e.ManagedProbe) || e.ManagedProbe == nil && expected.Disabled {
		s.ExecutionStatus = "skipped"
		s.Error = "所选供应商路由的身份或启停状态已变化。"
		return
	}
	wire := r.probeModel(e.Model)
	if reason := r.probeReason(); reason != "" {
		s.ExecutionStatus = "skipped"
		s.Error = reason
		return
	}
	if wire == "" {
		s.ExecutionStatus = "skipped"
		s.Error = "无法唯一核实当前模型的上游映射。"
		return
	}
	transport, _, err := proxyutil.BuildHTTPTransport(r.proxy)
	if err != nil {
		s.ExecutionStatus = "skipped"
		s.Error = "无法核实此提供商使用的代理。"
		return
	}
	if transport == nil {
		transport = proxyutil.NewDirectTransport()
	}
	defer transport.CloseIdleConnections()
	client := http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	request, fields, err := r.probeRequest(ctx, e, wire)
	if err != nil {
		s.ExecutionStatus = "skipped"
		s.Error = err.Error()
		return
	}
	capture := h.responseRecorder(e, "provider", r.sensitiveText)
	defer capture.attach(&s)
	response, err := client.Do(request)
	if err != nil {
		capture.ReadIncomplete = true
		s.Error = "供应商定向探测连接失败。"
		return
	}
	defer response.Body.Close()
	limit := e.ResponseLimit
	if limit < 1024 {
		limit = h.MaxResponseBytes
	}
	if limit < 1024 {
		limit = 262144
	}
	wireLimit := limit
	if (e.ManagedProbe == nil || manualDisabled) && response.StatusCode >= 200 && response.StatusCode < 300 {
		wireLimit = streamTransportLimit(limit)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, int64(wireLimit)+1))
	capture.httpBody(response.StatusCode, raw)
	capture.ReadIncomplete = err != nil || len(raw) > wireLimit
	if len(raw) > wireLimit {
		capture.Truncated = true
		capture.Diagnostic = "响应超过本轮传输上限，已停止读取"
	}
	// The response belongs to the wire model actually requested. Recheck the
	// selected route and its runtime state using the current CPA directory.
	if err := h.confirmProviderProbeState(ctx, expected); err != nil {
		capture.Unavailable = "unverified"
		if errors.Is(err, errProviderProbeStateChanged) {
			s.Evidence.ConditionsChanged = true
			s.Error = "定向探测期间所选路由的身份或启停状态已变化。"
		} else {
			s.Error = "定向探测后未能重新核实所选路由的身份和启停状态。"
		}
		return
	}
	if capture.ReadIncomplete {
		s.Error = "未收到完整且在大小限额内的供应商响应。"
		return
	}
	s.Evidence.AuthID = e.AuthID
	s.Evidence.RequestedModel = e.Model
	s.Evidence.PayloadFingerprint = fingerprint(fields)
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		s.Error = fmt.Sprintf("upstream HTTP %d", response.StatusCode)
		s.UpstreamCondition = managedUpstreamCondition(response.StatusCode, string(raw), wire, response.Header)
		return
	}
	output, model, usage, err := parseProviderAnswer(r.family, raw, limit)
	capture.parsed(err, model, wire, output)
	tokenLimited := errors.Is(err, errResponseTokenLimit)
	if model == "" || !tokenLimited && (err != nil || strings.TrimSpace(output) == "") {
		s.ExecutionStatus = "incomplete"
		s.Error = "未收到可核实的完整最终回答。"
		return
	}
	if capture.unsafeAnswer(output) || capture.unsafeAnswer(model) {
		capture.Unavailable = "sensitive"
		s.ExecutionStatus = "incomplete"
		s.Error = "响应包含敏感配置内容，已隐藏。"
		return
	}
	if len(output) > limit {
		capture.Diagnostic = "回答超过本轮字节上限"
		s.ExecutionStatus = "incomplete"
		s.Error = "供应商回答超过本轮字节上限。"
		return
	}
	if model != wire {
		s.ExecutionStatus = "incomplete"
		s.Error = "上游返回的模型与定向配置映射不一致。"
		return
	}
	s.Output, s.ResponseModel, s.Usage = output, model, usage
	if tokenLimited {
		s.ExecutionStatus, s.Reason = "incomplete", errResponseTokenLimit.Error()
		return
	}
	s.Evidence.ResolvedModel = model
	s.ExecutionStatus = "completed"
	return
}

// Persistent is a Codex Responses mode. Check the resolved model too, since
// an alias can look like Astra while routing to an unrelated upstream model.
func wireReasoningEffort(e Execution, wire string, codexResponses bool) (string, error) {
	switch e.Parameters.ReasoningEffort {
	case persistentEffort:
		if codexResponses && e.Source == "manual_test" && !e.Judge && e.AuthID != "" && e.AuthIndex != "" &&
			e.Provider == "codex" && e.Model == persistentModel && wire == persistentModel {
			return "disabled", nil
		}
		return "", errors.New("持续工作模式需要手动测试并绑定 GPT-6.3-Astra 的 Codex Responses 路由。")
	case "disabled":
		return "", errors.New("不能直接指定持续工作模式的传输参数。")
	default:
		return e.Parameters.ReasoningEffort, nil
	}
}

func codexResponsesFields(e Execution, wire string, stream bool, effort string) map[string]any {
	fields := map[string]any{
		"model": wire, "stream": stream, "store": false, "max_output_tokens": e.Parameters.MaxTokens,
		"input": []any{map[string]any{"role": "user", "content": []any{map[string]string{"type": "input_text", "text": e.Prompt}}}},
	}
	if e.System != "" {
		fields["instructions"] = e.System
	}
	if effort != "" {
		fields["reasoning"] = map[string]string{"effort": effort}
	}
	if e.Parameters.Temperature != nil {
		fields["temperature"] = *e.Parameters.Temperature
	}
	return fields
}

func (r providerRoute) probeRequest(ctx context.Context, e Execution, wire string) (*http.Request, map[string]any, error) {
	if r.family != "codex" {
		return nil, nil, fmt.Errorf("当前只支持 Codex AI 供应商配置的定向探测。")
	}
	effort, err := wireReasoningEffort(e, wire, true)
	if err != nil {
		return nil, nil, err
	}
	endpoint := strings.TrimRight(r.base, "/") + "/responses"
	headers := http.Header{"Content-Type": {"application/json"}, "Accept": {"text/event-stream"}}
	if key := configText(r.key["api-key"]); key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	fields := codexResponsesFields(e, wire, true, effort)
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, nil, fmt.Errorf("无法构造定向探测请求。")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, nil, fmt.Errorf("提供商地址无效。")
	}
	req.Header = headers
	custom, _ := r.effective("headers").(map[string]any)
	for name, v := range custom {
		if val := configText(v); val != "" {
			req.Header.Set(name, val)
		}
	}
	return req, fields, nil
}

func parseProviderAnswer(family string, raw []byte, limit int) (string, string, *Usage, error) {
	incomplete := fmt.Errorf("incomplete provider response")
	switch family {
	case "openai-compatibility":
		c := newCollector(limit)
		if err := c.Completion(raw); err != nil || c.refusal || c.finish != "stop" {
			return "", "", nil, incomplete
		}
		return c.text.String(), c.model, c.usage, nil
	case "codex", "meta", "xai":
		return parseManagedResponses(string(raw))
	}
	if !ojson.ValidBytes(raw) || uniqueJSON(raw) != nil {
		return "", "", nil, incomplete
	}
	root := ojson.ParseBytes(raw)
	if e := root.Get("error"); e.Exists() && e.Raw != "null" {
		return "", "", nil, incomplete
	}
	var text strings.Builder
	model := root.Get("model").String()
	parts := root.Get("content")
	switch family {
	case "claude":
		if root.Get("type").String() != "message" || root.Get("role").String() != "assistant" || root.Get("stop_reason").String() != "end_turn" {
			return "", "", nil, incomplete
		}
	case "gemini", "vertex":
		candidates := root.Get("candidates").Array()
		if len(candidates) != 1 || candidates[0].Get("finishReason").String() != "STOP" || candidates[0].Get("content.role").String() != "model" {
			return "", "", nil, incomplete
		}
		parts = candidates[0].Get("content.parts")
		model = root.Get("modelVersion").String()
	case "interactions":
		if nested := root.Get("interaction"); nested.Exists() {
			root = nested
		}
		if root.Get("status").String() != "completed" {
			return "", "", nil, incomplete
		}
		model = root.Get("model").String()
		seen := false
		for _, step := range root.Get("steps").Array() {
			switch step.Get("type").String() {
			case "thought", "user_input":
				if seen {
					return "", "", nil, incomplete
				}
			case "model_output":
				if seen {
					return "", "", nil, incomplete
				}
				seen = true
				parts = step.Get("content")
			default:
				return "", "", nil, incomplete
			}
		}
		if !seen {
			return "", "", nil, incomplete
		}
	default:
		return "", "", nil, incomplete
	}
	if !parts.IsArray() {
		return "", "", nil, incomplete
	}
	for _, part := range parts.Array() {
		t := part.Get("type").String()
		if (family == "gemini" || family == "vertex") && part.Get("thought").Bool() || family == "claude" && t == "thinking" {
			continue
		}
		v := part.Get("text")
		if v.Type != ojson.String || (family == "claude" || family == "interactions") && t != "text" || part.Get("functionCall").Exists() || part.Get("inlineData").Exists() {
			return "", "", nil, incomplete
		}
		text.WriteString(v.String())
	}
	return text.String(), model, nil, nil
}
