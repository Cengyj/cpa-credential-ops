package quality

import (
	"net/http"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func persistentOAuthExecution() Execution {
	return Execution{
		Source: "manual_test", ObjectType: objectOAuth, AuthID: "fixture.json", AuthIndex: "fixture-index",
		Provider: "codex", Model: "gpt-6.3-astra", Prompt: "What is 3 × 7?", System: "Return one number.",
		Parameters: Parameters{ReasoningEffort: "persistent", MaxTokens: 1024},
	}
}

func TestPersistentOAuthUsesResponsesInputAndChatOutput(t *testing.T) {
	for _, kind := range []string{"completion", "stream", "sse"} {
		t.Run(kind, func(t *testing.T) {
			e := persistentOAuthExecution()
			e.Parameters.Stream = kind != "completion"
			calls := 0
			check := func(req pluginapi.HostModelExecutionRequest) {
				calls++
				if req.EntryProtocol != "openai-response" || req.ExitProtocol != "openai" ||
					req.AuthID != e.AuthID || req.ForcedProvider != e.Provider || req.Stream != e.Parameters.Stream || req.Model != e.Model {
					t.Fatal("incorrect host protocol or binding", req)
				}
				body := ojson.NewDoc(req.Body)
				if body.Get("model").String() != e.Model || body.Get("reasoning.effort").String() != "disabled" ||
					body.Get("input.0.role").String() != "user" || body.Get("input.0.content.0.type").String() != "input_text" ||
					body.Get("input.0.content.0.text").String() != e.Prompt || body.Get("instructions").String() != e.System ||
					body.Get("max_output_tokens").Int() != int64(e.Parameters.MaxTokens) || body.Get("stream").Bool() != req.Stream ||
					!body.Get("store").Exists() || body.Get("store").Bool() || body.Get("reasoning_effort").Exists() ||
					body.Get("messages").Exists() || body.Get("max_tokens").Exists() {
					t.Fatalf("unexpected Responses request: %s", req.Body)
				}
			}
			host := &NativeHost{}
			var counts *nativeStreamCounts
			if e.Parameters.Stream {
				counts = attachNativeStream(t, host, nativeStreamChunks(t, "21", kind == "sse"), check)
			} else {
				host.Call = func(method string, in, out any) error {
					if method != "host.model.execute" {
						t.Fatal(method)
					}
					check(in.(pluginapi.HostModelExecutionRequest))
					*out.(*pluginapi.HostModelExecutionResponse) = pluginapi.HostModelExecutionResponse{
						StatusCode: http.StatusOK,
						Body:       []byte(`{"model":"wire","choices":[{"index":0,"message":{"content":"21"},"finish_reason":"stop"}],"usage":{"prompt_tokens":21,"completion_tokens":512,"total_tokens":533}}`),
					}
					return nil
				}
			}
			attachResponseFile(t, host, e.AuthID, e.AuthIndex)
			s := host.Execute(t.Context(), e)
			if calls != 1 || s.ResponseCapture == nil || s.ResponseCapture.ID == "" || s.Output != "21" || s.ExecutionStatus != "completed" || s.QualityVerdict != "unknown" ||
				s.Evidence.Verified || s.ResponseModel != "wire" || s.Usage == nil || s.Usage.Total != 533 {
				t.Fatal("invalid manual test result", calls, s)
			}
			if counts != nil && (counts.opens != 1 || counts.closes != 1 || s.TTFTMS == nil) {
				t.Fatal("invalid stream lifecycle", counts, s)
			}
		})
	}
}

func TestPersistentOAuthRejectsUnboundAndNonManualRequests(t *testing.T) {
	host := &NativeHost{Call: func(method string, _, _ any) error {
		t.Fatal("disallowed request reached host", method)
		return nil
	}}
	for name, change := range map[string]func(*Execution){
		"missing object type": func(e *Execution) { e.ObjectType = "" },
		"missing credential":  func(e *Execution) { e.AuthID = "" },
		"missing index":       func(e *Execution) { e.AuthIndex = "" },
		"scheduled":           func(e *Execution) { e.Source = "scheduled_probe" },
		"judge":               func(e *Execution) { e.Judge = true },
		"other provider":      func(e *Execution) { e.Provider = "openai" },
		"other model":         func(e *Execution) { e.Model = "gpt-6.2-sol" },
		"suffix":              func(e *Execution) { e.Model += "(disabled)" },
		"raw wire value":      func(e *Execution) { e.Parameters.ReasoningEffort = "disabled" },
	} {
		t.Run(name, func(t *testing.T) {
			e := persistentOAuthExecution()
			change(&e)
			if s := host.Execute(t.Context(), e); s.ExecutionStatus != "skipped" || s.Error == "" || s.QualityVerdict != "unknown" {
				t.Fatal(s)
			}
		})
	}
}
