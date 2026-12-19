package quality

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/MoeForge/moego/ojson"
)

const responseCaptureLimit = 1 << 20

// ResponseCapture is the bounded metadata included in a run. Only the
// authenticated per-sample endpoint can read the separately stored body.
type ResponseCapture struct {
	ID             string `json:"id,omitempty"`
	Source         string `json:"source"`
	Format         string `json:"format"`
	HTTPStatus     int    `json:"http_status,omitempty"`
	ReceivedBytes  int    `json:"received_bytes"`
	StoredBytes    int    `json:"stored_bytes"`
	Truncated      bool   `json:"truncated,omitempty"`
	Redacted       bool   `json:"redacted,omitempty"`
	ReadIncomplete bool   `json:"read_incomplete,omitempty"`
	Diagnostic     string `json:"diagnostic,omitempty"`
	Unavailable    string `json:"unavailable,omitempty"`
}

// The private body only lives until the sample's write transaction.
type pendingResponse struct {
	runID   string
	capture *ResponseCapture
	body    string
}

// The recorder observes the bytes read by the existing transport. Its own
// storage limit and privacy filter never supply input to the answer parser.
type responseRecorder struct {
	ResponseCapture
	disabled      bool
	guards        []func(string) bool
	managementKey string
	raw           []byte
	records       []int
}

func (h *NativeHost) responseRecorder(e Execution, source string, guard ...func(string) bool) *responseRecorder {
	r := &responseRecorder{ResponseCapture: ResponseCapture{Source: source}, disabled: e.Judge, guards: guard}
	if h != nil && h.Management != nil {
		h.Management.mu.RLock()
		r.managementKey = h.Management.key
		h.Management.mu.RUnlock()
	}
	return r
}

func (r *responseRecorder) sensitive(text string) bool {
	if text == "" {
		return false
	}
	if r.managementKey != "" && strings.Contains(text, r.managementKey) {
		return true
	}
	for _, guard := range r.guards {
		if guard(text) {
			return true
		}
	}
	return false
}

func (r *responseRecorder) unsafeAnswer(text string) bool {
	// An ordinary answer can legitimately contain JSON fields such as
	// "input" or "summary". Those envelope fields are filtered only from the
	// diagnostic copy, not used to classify the answer.
	return r.sensitive(text) || unsafeResponseText.MatchString(text)
}

// The SDK can renew the pinned file while executing a native request. Compare
// against both sets of private values in memory only. If the file cannot be
// verified, preserve ordinary execution semantics but omit the extra payload.
func (r *responseRecorder) protectHostResponse(ctx context.Context, h *NativeHost, e Execution) func() {
	if r.disabled || e.ObjectType != objectOAuth || e.AuthID == "" || e.AuthIndex == "" {
		return func() {}
	}
	read := func() (CredentialSnapshot, bool) {
		snapshot, _, data, err := h.readCredentialProfile(ctx, e.AuthID, e.AuthIndex, true)
		if err != nil || snapshot.Provider != e.Provider {
			return CredentialSnapshot{}, false
		}
		profile := &manualFileRoute{data: data, proxy: configText(data["proxy_url"])}
		r.guards = append(r.guards, profile.sensitiveText)
		return snapshot, true
	}
	before, ok := read()
	if !ok {
		r.Unavailable = "unverified"
		return func() {}
	}
	return func() {
		if after, ok := read(); !ok || !sameSnapshot(before, after) || before.AccountFingerprint != after.AccountFingerprint {
			r.Unavailable = "unverified"
		}
	}
}

func (r *responseRecorder) receive(b []byte) {
	if r.disabled {
		return
	}
	r.ReceivedBytes += len(b)
	left := responseCaptureLimit - len(r.raw)
	if len(b) > left {
		r.Truncated = true
	}
	r.raw = append(r.raw, b[:min(left, len(b))]...)
}

// CPA may return whole scanner records without a delimiter or split one
// record over several callbacks. Remember consumed boundaries for filtering
// without inserting bytes into the saved response.
func (r *responseRecorder) endRecord() {
	if len(r.raw) == 0 || r.Truncated || r.raw[len(r.raw)-1] == '\n' {
		return
	}
	if len(r.records) == 0 || r.records[len(r.records)-1] < len(r.raw) {
		r.records = append(r.records, len(r.raw))
	}
}

// For an oversized HTTP event stream, prefer complete events around both the
// start and terminal event. The gap is explicit even in a standalone download.
func (r *responseRecorder) httpBody(status int, raw []byte) {
	r.HTTPStatus = status
	if r.disabled {
		return
	}
	if len(raw) > responseCaptureLimit && looksLikeSSE(string(raw[:256])) {
		const marker = "\n: [credential-ops: middle of response omitted]\n\n"
		const head = responseCaptureLimit / 4
		// Never detach a data line from its event name (especially reasoning).
		start := responseEventBoundary(raw[:head], true)
		window := len(raw) - (responseCaptureLimit - start - len(marker))
		if i := responseEventBoundary(raw[window:], false); i > 0 && window+i < len(raw) {
			r.raw = append(r.raw, raw[:start]...)
			r.raw = append(r.raw, marker...)
			r.raw = append(r.raw, raw[window+i:]...)
			r.Truncated, r.ReceivedBytes = true, len(raw)
			return
		}
	}
	r.receive(raw)
}

func responseEventBoundary(data []byte, last bool) int {
	boundary := 0
	for _, blank := range [][]byte{[]byte("\n\n"), []byte("\n\r\n")} {
		if last {
			if i := bytes.LastIndex(data, blank); i >= 0 {
				boundary = max(boundary, i+len(blank))
			}
		} else if i := bytes.Index(data, blank); i >= 0 && (boundary == 0 || i+len(blank) < boundary) {
			boundary = i + len(blank)
		}
	}
	return boundary
}

func looksLikeSSE(raw string) bool {
	s := strings.TrimSpace(raw)
	return strings.HasPrefix(s, "data:") || strings.HasPrefix(s, "event:") || strings.HasPrefix(s, ":") || strings.HasPrefix(s, "id:")
}

// Diagnostics come only from this allowlist. Arbitrary upstream, callback and
// transport errors may include private data and are never used here.
func (r *responseRecorder) parsed(err error, model, expected, output string) {
	switch {
	case errors.Is(err, errResponseTokenLimit):
		r.Diagnostic = "上游报告已达到输出令牌上限"
	case err != nil:
		switch err.Error() {
		case "invalid responses event", "invalid upstream JSON", "invalid responses stream", "invalid SSE line", "incomplete SSE frame":
			r.Diagnostic = "响应格式异常或事件内容不完整"
		case "missing completed responses result", "premature stream EOF":
			r.Diagnostic = "没有收到可确认成功的完成事件"
		case "missing final responses answer", "invalid responses output", "no completion choices":
			r.Diagnostic = "终态中缺少可用的最终回答"
		case "unconfirmed responses output items":
			r.Diagnostic = "终态未附回答，流中的输出项无法核实"
		case "conflicting responses identity", "conflicting completion identity":
			r.Diagnostic = "响应标识或模型在传输中发生变化"
		case "conflicting responses event type", "event after responses completion", "event after responses stream end", "data after terminal event":
			r.Diagnostic = "事件类型或完成顺序相互矛盾"
		case "unconfirmed responses message status", "invalid partial responses message status", "responses result contains incomplete details":
			r.Diagnostic = "上游没有确认消息完整结束"
		case "unknown responses message phase", "unexpected message after final answer", "non-assistant responses message":
			r.Diagnostic = "无法唯一确认助手的最终消息"
		case "invalid response model":
			r.Diagnostic = "上游模型标识格式无效"
		case "refused or non-text answer", "non-answer responses output", "non-text content", "incomplete or refused answer":
			r.Diagnostic = "收到拒答、非文本输出或未完成回答"
		case "incomplete responses result", "responses result contains an error", "upstream error event":
			r.Diagnostic = "上游在响应中报告了错误或未完成状态"
		case "response transport limit exceeded", "response frame limit exceeded", "response answer limit exceeded", "response limit exceeded", "output limit exceeded":
			r.Diagnostic = "响应超过本轮大小上限"
		default:
			r.Diagnostic = "无法核实响应的完整性"
		}
	case expected != "" && model == "":
		r.Diagnostic = "响应缺少模型标识"
	case expected != "" && expected != model:
		r.Diagnostic = "响应模型与请求的上游模型不一致"
	case strings.TrimSpace(output) == "":
		r.Diagnostic = "没有提取到非空回答"
	}
}

func (r *responseRecorder) attach(s *Sample) {
	if r.unsafeAnswer(s.Error) {
		s.Error = "host operation failed (sensitive details omitted)"
	}
	if r.disabled {
		return
	}
	// Copy metadata out of the recorder so its buffers, key and guard
	// closures cannot be kept alive by a historical sample.
	m := r.ResponseCapture
	s.ResponseCapture = &m
	if m.HTTPStatus != 0 && (m.HTTPStatus < 200 || m.HTTPStatus >= 300) {
		m.Diagnostic = "上游返回了非成功 HTTP 状态"
	}
	if m.Unavailable != "" {
		return
	}
	if len(r.raw) == 0 {
		m.Unavailable = "empty"
		return
	}
	if m.Truncated || m.ReadIncomplete {
		for len(r.raw) > 0 {
			_, n := utf8.DecodeLastRune(r.raw)
			if n != 1 || r.raw[len(r.raw)-1] < utf8.RuneSelf {
				break
			}
			r.raw = r.raw[:len(r.raw)-1]
			m.Truncated = true
		}
	}
	if len(r.raw) == 0 || !utf8.Valid(r.raw) || bytes.IndexByte(r.raw, 0) >= 0 {
		m.Unavailable = "binary"
		return
	}
	raw := string(r.raw)
	switch {
	case looksLikeSSE(raw):
		m.Format = "sse"
	case len(r.records) != 0:
		m.Format = "chunks"
	case ojson.Valid(raw):
		m.Format = "json"
	default:
		m.Format = "text"
	}
	clean, ok := filterResponse(raw, r.records, r.sensitive)
	if !ok {
		m.Unavailable = "sensitive"
		return
	}
	m.Redacted = clean != raw
	// A visible redaction marker can be longer than the original value.
	if len(clean) > responseCaptureLimit {
		n := responseCaptureLimit
		for !utf8.RuneStart(clean[n]) {
			n--
		}
		clean, m.Truncated = clean[:n], true
	}
	m.ID, m.StoredBytes = ID(), len(clean)
	s.pendingResponse = &pendingResponse{capture: &m, body: clean}
}
