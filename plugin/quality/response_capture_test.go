package quality

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func requireCaptured(t *testing.T, s Sample, source, format, body string) {
	t.Helper()
	c, p := s.ResponseCapture, s.pendingResponse
	if c == nil || p == nil || p.capture != c || c.Source != source || c.Format != format || c.Unavailable != "" ||
		!validRuleToken(c.ID) || c.StoredBytes != len(body) || p.body != body || c.ReceivedBytes < c.StoredBytes {
		t.Fatalf("missing or inconsistent response metadata: %+v", c)
	}
	cloned := cloneSamples([]Sample{s})[0]
	if cloned.pendingResponse != nil || cloned.ResponseCapture == c || *cloned.ResponseCapture != *c {
		t.Fatal("sample clone retained pending data or shared mutable metadata")
	}
}

func requireOmitted(t *testing.T, s Sample, reason string) {
	t.Helper()
	c := s.ResponseCapture
	if c == nil || c.Unavailable != reason || c.ID != "" || c.StoredBytes != 0 || s.pendingResponse != nil {
		t.Fatalf("unsafe or unavailable response was retained: %+v", c)
	}
}

func captureProvider(t *testing.T, body string, setup func(*configAdapterFixture)) Sample {
	t.Helper()
	f := newConfigAdapterFixture(t)
	f.responseBody = body
	if setup != nil {
		setup(f)
	}
	before := f.codexSnapshot("single-key-one")
	s := f.host.Execute(t.Context(), Execution{
		ObjectType: objectProvider, AuthID: before.AuthID, AuthIndex: before.AuthIndex, Provider: before.Provider,
		IdentityVersion: before.providerIdentityVersion(), ManagedProbe: &before, Model: "alias", Source: "scheduled_probe",
		Prompt: "Synthetic prompt", Parameters: Parameters{Stream: true, MaxTokens: 4096, ReasoningEffort: "high"},
	})
	if s.QualityVerdict != "unknown" || f.attempts != 0 || f.writes != 0 {
		t.Fatal("recording an upstream response caused a verdict or write")
	}
	return s
}

func TestCaptureProviderBeforeParsing(t *testing.T) {
	const partial = "event: response.output_text.delta\r\ndata: " + `{"type":"response.output_text.delta","delta":"未经核实-21"}` + "\r\n\r\ndata: [DONE]\r\n\r\n"
	const malformed = "data: " + `{"type":"response.output_text.delta","delta":"截断-21"`
	full := itemCreatedFrame + itemDoneFrame(0, itemFinalMessage) + itemCompleteFrame + itemEndFrame
	for _, tc := range []struct{ name, body, status, format, answer, diagnostic string }{
		{"no terminal", partial, "incomplete", "sse", "", "完成事件"},
		{"invalid JSON", malformed, "incomplete", "sse", "", "格式异常"},
		{"missing answer", itemCompleteFrame, "incomplete", "sse", "", "最终回答"},
		{"unexpected JSON", " {\n  \"example\": \"保留空白 21\" \n}\r\n", "incomplete", "json", "", "格式异常"},
		{"plain text", "unexpected offline body \r\n", "incomplete", "text", "", "格式异常"},
		{"completed from item", full, "completed", "sse", "21", ""},
		{"wrong model", strings.ReplaceAll(full, `"wire"`, `"other"`), "incomplete", "sse", "", "模型"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := captureProvider(t, tc.body, nil)
			requireCaptured(t, s, "provider", tc.format, tc.body)
			c := s.ResponseCapture
			if s.ExecutionStatus != tc.status || s.Output != tc.answer || c.HTTPStatus != 200 || c.ReceivedBytes != len(tc.body) || c.ReadIncomplete || c.Truncated || c.Redacted ||
				!strings.Contains(c.Diagnostic, tc.diagnostic) || tc.diagnostic == "" && c.Diagnostic != "" {
				t.Fatalf("wrong execution or capture result: status=%q metadata=%+v", s.ExecutionStatus, c)
			}
			if encoded, err := json.Marshal(s); err != nil || bytes.Contains(encoded, []byte("未经核实")) || bytes.Contains(encoded, []byte("msg_demo")) {
				t.Fatal("raw content was exposed by ordinary sample serialization")
			}
		})
	}
}

func TestCaptureProviderHTTPAndInterruptedRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		cut  bool
	}{
		{"error", 503, `{"error":{"message":"temporary failure"}}`, false},
		{"empty", 204, "", false},
		{"broken connection", 200, "data: {\"partial\":\"from a broken socket\"}\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Fixture-Private", "discard-this-header")
				if tc.cut {
					w.Header().Set("Content-Length", fmt.Sprint(len(tc.body)+20))
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(up.Close)
			s := captureProvider(t, "", func(f *configAdapterFixture) { f.groups["codex"][0]["base-url"] = up.URL + "/v1" })
			if tc.body == "" {
				requireOmitted(t, s, "empty")
			} else {
				format := "json"
				if tc.cut {
					format = "sse"
				}
				requireCaptured(t, s, "provider", format, tc.body)
			}
			if s.ResponseCapture.HTTPStatus != tc.code || s.ResponseCapture.ReadIncomplete != tc.cut || s.ExecutionStatus == "completed" || s.Output != "" {
				t.Fatal("failed HTTP response was treated as a complete answer")
			}
		})
	}
}

func TestCaptureRejectsKnownSecretsAndChangedRoute(t *testing.T) {
	for _, input := range []string{
		`{"error":{"message":"single-key-one"}}`,
		`{"error":{"message":"single\u002dkey-one"}}`,
		`{"error":{"message":"offline\u002dpanel"}}`,
		"data: " + `{"type":"response.output_text.delta","delta":"single-"}` + "\n\ndata: " + `{"type":"response.output_text.delta","delta":"key-one"}` + "\n",
		"data: " + `{"data":{"text":"single-"},"nested":[{"text":"key-one"}]}` + "\n",
		"data: " + `{"error":"Authorization: Bearer fixture-value"}` + "\n",
		"data: " + `{"error":"sk-abcdef0123456789000"}` + "\n",
		"data: " + `{"reasoning_content":"private`,
		"data: " + `{"error":"single\u002dkey-one`,
	} {
		requireOmitted(t, captureProvider(t, input, nil), "sensitive")
	}
	s := captureProvider(t, itemCompleteFrame, func(f *configAdapterFixture) {
		f.afterRequest = func() { f.groups["codex"][0]["keys"].([]any)[0].(providerObject)["excluded-models"] = []any{"*"} }
	})
	requireOmitted(t, s, "unverified")
}

func TestCaptureMasksPrivateSpansAndPreservesStructure(t *testing.T) {
	const private = "fixture-private-value"
	const nested = `{"type":"response.completed","response":{"output":[{"type":"reasoning","summary":[{"text":"fixture-private-value"}],"encrypted_content":"fixture-private-value"},{"type":"message","content":[{"type":"output_text","text":"21"}]}],"usage":{"output_tokens_details":{"reasoning_tokens":9}},"instructions":"fixture-private-value"}}`
	raw := "event: response.reasoning_summary_text.delta\r\ndata: " + `{"delta":"fixture-private-value","type":"response.reasoning_summary_text.delta"}` + "\r\n\r\n" +
		"data: " + `{"type":"response.output_item.done","item":{"summary":"fixture-private-value","t\u0079pe":"reasoning","text":"fixture-private-value"}}` + "\n\n" +
		"data: " + nested + "\n\n" + itemEndFrame
	s := captureProvider(t, raw, nil)
	if s.pendingResponse == nil || !s.ResponseCapture.Redacted || s.Output != "21" && s.ExecutionStatus == "completed" {
		t.Fatalf("private reasoning discarded safe output: %+v", s.ResponseCapture)
	}
	redacted := s.pendingResponse.body
	if strings.Contains(redacted, private) || !strings.Contains(redacted, `"text":"21"`) || !strings.Contains(redacted, `"reasoning_tokens":9`) ||
		!strings.Contains(redacted, "\r\n\r\n") || !strings.HasSuffix(redacted, itemEndFrame) {
		t.Fatal("redaction leaked a private value or damaged unmodified event fields")
	}
	for _, line := range strings.Split(redacted, "\n") {
		if value, ok := strings.CutPrefix(line, "data: "); ok && strings.TrimSpace(value) != "[DONE]" && !ojson.Valid(value) {
			t.Fatal("redaction produced invalid JSON")
		}
	}
	for _, name := range []string{"Api_Key", "Authorization", "proxy-authorization", "Cookie", "session_id", "access_token", "password", "x-management-key", "account_id", "request", "headers", "reasoning_content", "reasoning", "input", "messages", "metadata", "encrypted_content", "refreshToken", `auth\u006frization`} {
		r := (&NativeHost{}).responseRecorder(Execution{}, "host")
		r.httpBody(200, []byte(`{"answer":"21","`+name+`":"fixture-private-value","`+name+`":"fixture-private-value"}`))
		r.attach(&s)
		if s.pendingResponse == nil || !s.ResponseCapture.Redacted || strings.Contains(s.pendingResponse.body, private) || !ojson.Valid(s.pendingResponse.body) {
			t.Fatalf("did not redact private field %s", name)
		}
	}
}

func TestCaptureHostBoundariesAndJudgeIsolation(t *testing.T) {
	for _, sse := range []bool{true, false} {
		h := &NativeHost{}
		chunks := nativeStreamChunks(t, "完整答复", sse)
		all := bytes.Join(chunks, nil)
		attachNativeStream(t, h, chunks, nil)
		s := h.Execute(t.Context(), Execution{Parameters: Parameters{Stream: true, MaxTokens: 256}})
		format := "chunks"
		if sse {
			format = "sse"
		}
		requireCaptured(t, s, "host", format, string(all))
		if s.ExecutionStatus != "completed" || s.Output != "完整答复" || s.ResponseCapture.ReadIncomplete {
			t.Fatal("stream observation changed parsing")
		}
	}
	body := `{"model":"a","choices":[{"message":{"content":"4"},"finish_reason":"stop"}]}`
	h := &NativeHost{Call: func(method string, in, out any) error {
		res := out.(*pluginapi.HostModelExecutionResponse)
		res.StatusCode, res.Body = 200, []byte(body)
		return nil
	}}
	s := h.Execute(t.Context(), Execution{})
	requireCaptured(t, s, "host", "json", body)
	judge := h.Execute(t.Context(), Execution{Judge: true})
	if judge.Output != "4" || judge.ResponseCapture != nil || judge.pendingResponse != nil {
		t.Fatal("independent judge response attached to subject")
	}
}

func TestCaptureHostInterruptedAndPrivateStreams(t *testing.T) {
	first := nativeStreamEvent(t, "片段", "")
	h := &NativeHost{}
	attachNativeStream(t, h, [][]byte{first}, nil)
	base := h.Call
	reads := 0
	h.Call = func(method string, in, out any) error {
		if method == "host.model.stream_read" {
			reads++
			if reads == 2 {
				res := out.(*pluginapi.HostModelStreamReadResponse)
				res.Error = "private-callback-error"
				return nil
			}
		}
		return base(method, in, out)
	}
	s := h.Execute(t.Context(), Execution{Parameters: Parameters{Stream: true}})
	requireCaptured(t, s, "host", "chunks", string(first))
	if !s.ResponseCapture.ReadIncomplete || s.ExecutionStatus == "completed" || strings.Contains(s.Error, "private-callback-error") {
		t.Fatal("unverified stream was exposed or treated as complete")
	}
	private := []byte(`{"model":"wire","choices":[{"delta":{"reasoning_content":"fixture-private"},"finish_reason":null}]}`)
	h = &NativeHost{}
	attachNativeStream(t, h, [][]byte{private[:5], private[5:], nativeStreamEvent(t, "21", "stop")}, nil)
	s = h.Execute(t.Context(), Execution{Parameters: Parameters{Stream: true}})
	if s.ExecutionStatus != "completed" || s.Output != "21" || s.pendingResponse == nil || !s.ResponseCapture.Redacted || strings.Contains(s.pendingResponse.body, "fixture-private") ||
		!strings.Contains(s.pendingResponse.body, `"content":"21"`) {
		t.Fatal("split callback records leaked private content or lost the answer")
	}
}

func TestCaptureLimitAndTextSafety(t *testing.T) {
	for _, body := range []string{strings.Repeat("答", responseCaptureLimit/3+5), itemCreatedFrame + strings.Repeat("data: {\"delta\":\"片段\"}\n\n", 50000) + itemCompleteFrame + itemEndFrame} {
		r := (&NativeHost{}).responseRecorder(Execution{}, "provider")
		r.httpBody(200, []byte(body))
		var s Sample
		r.attach(&s)
		if !s.ResponseCapture.Truncated || s.ResponseCapture.ReadIncomplete || s.ResponseCapture.ReceivedBytes != len(body) || s.pendingResponse == nil ||
			len(s.pendingResponse.body) > responseCaptureLimit || !utf8.ValidString(s.pendingResponse.body) {
			t.Fatalf("capture limit failed: %+v", s.ResponseCapture)
		}
		if strings.HasPrefix(body, "data:") && (!strings.HasPrefix(s.pendingResponse.body, itemCreatedFrame) || !strings.HasSuffix(s.pendingResponse.body, itemCompleteFrame+itemEndFrame)) {
			t.Fatal("lost the beginning or terminal event of oversized SSE")
		}
	}
	for _, body := range [][]byte{{0, 'a'}, {0xff, 0x01}, {}} {
		r := (&NativeHost{}).responseRecorder(Execution{}, "host")
		r.httpBody(200, body)
		var s Sample
		r.attach(&s)
		reason := "binary"
		if len(body) == 0 {
			reason = "empty"
		}
		requireOmitted(t, s, reason)
	}
}

func TestCaptureManagementAndDisabledProbe(t *testing.T) {
	for _, provider := range []string{"codex", "openai-compatibility"} {
		f := newManualWireFixture(t, provider)
		s := f.execute(t, "wire")
		if s.ExecutionStatus != "completed" || s.ResponseCapture == nil || s.ResponseCapture.Source != "management" || s.pendingResponse == nil ||
			!strings.Contains(s.pendingResponse.body, "correct") || strings.Contains(s.pendingResponse.body, "status_code") || strings.Contains(s.pendingResponse.body, "test-access-token") {
			t.Fatal("disabled manual probe retained the wrong envelope")
		}
		f.answer = "test-access-token"
		requireOmitted(t, f.execute(t, "wire"), "sensitive")
	}
	f := managementTestFixture(t)
	rule := f.rule(t, deleteCredential, false, false)
	const raw = "data: " + `{"type":"response.output_text.delta","delta":"evidence-only-test-21"}` + "\n\ndata: [DONE]\n\n"
	f.upstreamBody = raw
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || len(runs[0].Samples) != 2 || f.deletes != 0 || len(f.patches) != 0 {
		t.Fatalf("incomplete probe caused a mutation or lost its run: %v", err)
	}
	run := runs[0]
	for _, s := range run.Samples {
		if s.ResponseCapture == nil || s.ResponseCapture.Source != "management" || s.pendingResponse != nil || s.Output != "" || s.QualityVerdict != "unknown" ||
			s.ResponseCapture.Diagnostic == "" {
			t.Fatal("wrong persisted result")
		}
		res := ruleAPI(f.engine, "GET", "/runs/response", "", url.Values{"id": {run.ID}, "ref": {s.ResponseCapture.ID}})
		var detail responseDetail
		if res.StatusCode != 200 || json.Unmarshal(res.Body, &detail) != nil || detail.Body != raw {
			t.Fatal("failure body not retrievable")
		}
	}
	public, _ := json.Marshal(run)
	if bytes.Contains(public, []byte("evidence-only-test-21")) {
		t.Fatal("private response present in ordinary detail")
	}
	f.upstreamBody = `{"error":{"message":"offline\u002dupstream-secret"}}`
	runs, err = f.round(t, rule)
	if err != nil || len(runs) != 1 || len(runs[0].Samples) != 2 {
		t.Fatal(err)
	}
	for _, s := range runs[0].Samples {
		requireOmitted(t, s, "sensitive")
	}
	db, err := os.ReadFile(filepath.Join(f.engine.cfg.DataDir, "quality.db"))
	if err != nil || bytes.Contains(db, []byte("offline-management-only")) || bytes.Contains(db, []byte("offline-upstream-secret")) ||
		bytes.Contains(db, []byte(`offline\u002dupstream-secret`)) {
		t.Fatal("secret entered the on-disk quality store")
	}
}

// Keep tests of the native model protocol strict about the two read-only
// callbacks used to protect the response. No other identity may be inspected.
func attachResponseFile(t *testing.T, h *NativeHost, id, index string) {
	t.Helper()
	previous := h.Call
	h.Call = func(method string, in, out any) error {
		if method != "host.auth.get_runtime" && method != "host.auth.get" {
			return previous(method, in, out)
		}
		if in.(pluginapi.HostAuthGetRequest).AuthIndex != index {
			t.Fatal("response guard read a different file")
		}
		if method == "host.auth.get_runtime" {
			out.(*pluginapi.HostAuthGetRuntimeResponse).Auth = pluginapi.HostAuthFileEntry{ID: id, AuthIndex: index, Provider: "codex", Type: "codex", Source: "file", AccountType: "oauth", Status: "active", Name: id}
		} else {
			*out.(*pluginapi.HostAuthGetResponse) = pluginapi.HostAuthGetResponse{AuthIndex: index, Name: id, JSON: []byte(`{"type":"codex","access_token":"temporary-file-value"}`)}
		}
		return nil
	}
}

func TestCaptureProtectionAcrossRefresh(t *testing.T) {
	const value = "synthetic-refreshed-fixture"
	for _, code := range []int{200, 400} {
		f := managementTestFixture(t)
		before, err := f.host.CredentialSnapshot(t.Context(), "one", "one")
		if err != nil {
			t.Fatal(err)
		}
		base := f.host.Call
		f.host.Call = func(method string, in, out any) error {
			err := base(method, in, out)
			if method == "host.auth.get" && err == nil {
				f.mu.Lock()
				changed := f.probes > 0
				f.mu.Unlock()
				if changed {
					res := out.(*pluginapi.HostAuthGetResponse)
					res.JSON = bytes.ReplaceAll(res.JSON, []byte("offline-upstream-secret"), []byte(value))
				}
			}
			return err
		}
		f.answers["a"], f.upstreamStatus = value, code
		s := f.host.Execute(t.Context(), Execution{Source: "scheduled_probe", ManagedProbe: &before, ObjectType: objectOAuth, AuthID: "one", AuthIndex: "one", Provider: "codex", Model: "a", Parameters: Parameters{ReasoningEffort: "high", MaxTokens: 4096}})
		requireOmitted(t, s, "sensitive")
		if s.Output != "" || s.ExecutionStatus == "completed" || s.QualityVerdict != "unknown" {
			t.Fatal("exposed a refreshed value")
		}
	}
}

func TestCaptureIsolatesNativeFileValues(t *testing.T) {
	for _, text := range []string{"offline-upstream-secret", "offline-management-only", "Authorization: Bearer private-example", "<think>private-example</think>21", "sk-synthetic-sample-0000"} {
		f := managementTestFixture(t)
		attachNativeStream(t, f.host, nativeStreamChunks(t, text, false), nil)
		s := f.host.Execute(t.Context(), Execution{Source: "manual_test", ObjectType: objectOAuth, AuthID: "one", AuthIndex: "one", Provider: "codex", Model: "a", Parameters: Parameters{Stream: true}})
		requireOmitted(t, s, "sensitive")
		if s.Output != "" || s.ExecutionStatus == "completed" {
			t.Fatal("exposed a sensitive native answer")
		}
	}
	f := managementTestFixture(t)
	f.host.Call = func(method string, in, out any) error {
		return fmt.Errorf("callback rejected for offline-management-only")
	}
	s := f.host.Execute(t.Context(), Execution{Source: "manual_test", ObjectType: objectOAuth, AuthID: "one", AuthIndex: "one", Provider: "codex", Model: "a", Parameters: Parameters{Stream: true}})
	if strings.Contains(s.Error, "offline-management-only") {
		t.Fatal("management secret in error field")
	}
}

func TestCaptureUnstructuredPrivateContent(t *testing.T) {
	for _, raw := range []string{
		`{"parts":[{"thought":true,"text":"private-marker"}]}`,
		`{"message":{"analysis":"private-marker","content":"21"}}`,
		`{"error":{"message":"{\"reasoning\":\"private-marker\"}"}}`,
		`{"error":{"message":"{\"headers\":{\"X-Trace\":\"private-marker\"}}"}}`,
		`{"error":{"message":"{\"request\":{\"messages\":[{\"role\":\"user\",\"content\":\"private-marker\"}]}}"}}`,
		`{"x-auth-token":"private-marker","x-session-token":"private-marker","x-goog-api-key":"private-marker"}`,
		`{"message":"token=private-marker"}`,
		`{"url":"https://offline.invalid/?X-Amz-Credential=private-marker&X-Amz-Signature=private-marker"}`,
		`data: {"choices":[{"delta":{"thinking_content":"private-marker`,
		`data: {"data":{"account_id":"private-marker`,
		`data: {"data":{"device_id":"private-marker`,
		`data: {"error":{"credentials":"private-marker`,
		`data: {"thought":"private-marker`,
		"data: {\"type\":\"reasoning\",\n" + "data: \"content\":\"private-marker\"}\n",
	} {
		r := (&NativeHost{}).responseRecorder(Execution{}, "host")
		r.httpBody(200, []byte(raw))
		var s Sample
		r.attach(&s)
		if s.pendingResponse != nil && (strings.Contains(s.pendingResponse.body, "private-marker") || !s.ResponseCapture.Redacted) {
			t.Fatal("retained private value from nested or partial input")
		}
	}
}

func TestCaptureLargeEventsKeepTheirPrivacyLabels(t *testing.T) {
	for _, sep := range []string{"\n", "\r\n"} {
		prefix := strings.Repeat(": harmless"+sep+sep, 24000)
		middle := strings.Repeat(": more"+sep+sep, 45000)
		const marker = "\n: [credential-ops: middle of response omitted]\n\n"
		first := responseEventBoundary([]byte(prefix)[:responseCaptureLimit/4], true)
		private := "event: response.reasoning_text.delta" + sep
		data := "data: {\"delta\":\"private-marker\"}" + sep + sep
		suffix := data + ":" + strings.Repeat("x", responseCaptureLimit-first-len(marker)-len(data)-len(sep)-len(itemCompleteFrame)-4) + sep + itemCompleteFrame
		raw := prefix + middle + private + suffix
		r := (&NativeHost{}).responseRecorder(Execution{}, "provider")
		r.httpBody(200, []byte(raw))
		var s Sample
		r.attach(&s)
		if !s.ResponseCapture.Truncated || s.pendingResponse == nil || strings.Contains(s.pendingResponse.body, "private-marker") || !strings.HasSuffix(s.pendingResponse.body, itemCompleteFrame) {
			t.Fatal("truncation changed event privacy or lost terminal frame")
		}
	}
}

func TestCaptureMismatchedModelCannotTriggerDisposition(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, deleteCredential, false, false)
	f.upstreamBody = itemCreatedFrame + itemDoneFrame(0, itemFinalMessage) + itemCompleteFrame + itemEndFrame
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || len(runs[0].Samples) != 2 || f.deletes != 0 || len(f.patches) != 0 || runs[0].ActionStatus != "insufficient_evidence" {
		t.Fatalf("unmatched model triggered a decision: %v", err)
	}
	for _, s := range runs[0].Samples {
		if s.Output != "" || s.ExecutionStatus != "incomplete" || s.QualityVerdict != "unknown" || s.ResponseCapture == nil || !strings.Contains(s.ResponseCapture.Diagnostic, "模型") {
			t.Fatal("unmatched model supplied an answer")
		}
	}
}

func TestCaptureRedactionNeverRewritesBusinessInput(t *testing.T) {
	f := newConfigAdapterFixture(t)
	const text = `{"input":"21","summary":"ordinary structured answer"}`
	f.answer = text
	before := f.codexSnapshot("single-key-one")
	s := f.host.Execute(t.Context(), Execution{ObjectType: objectProvider, AuthID: before.AuthID, AuthIndex: before.AuthIndex, Provider: before.Provider, ManagedProbe: &before, Model: "alias", Source: "scheduled_probe", Parameters: Parameters{Stream: true, MaxTokens: 4096}})
	if s.Output != text || s.ExecutionStatus != "completed" {
		t.Fatal("diagnostic masking changed a normal structured answer")
	}
	requireOmitted(t, s, "sensitive")
	r := (&NativeHost{}).responseRecorder(Execution{}, "provider")
	r.httpBody(200, []byte(`{"token":"a","answer":21}`))
	s = Sample{}
	r.attach(&s)
	if s.pendingResponse == nil || s.pendingResponse.body != `{"token":"[已隐藏]","answer":21}` || !s.ResponseCapture.Redacted {
		t.Fatal("a short secret was replaced with a misleading value")
	}
}
