package quality

import (
	"fmt"
	"strings"
	"testing"
)

func TestCommercialChatAnswerRejectsToolAndForeignChoice(t *testing.T) {
	for _, tc := range []struct{ name, choice string }{
		{"legacy function", `"message":{"content":"5","function_call":{"name":"lookup","arguments":"{}"}}`},
		{"nonzero choice", `"index":1,"message":{"content":"5"}`},
		{"negative choice", `"index":-1,"message":{"content":"5"}`},
		{"string choice", `"index":"0","message":{"content":"5"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := fmt.Sprintf(`{"model":"wire","choices":[{%s,"finish_reason":"stop"}]}`, tc.choice)
			if _, _, _, err := parseProviderAnswer("openai-compatibility", []byte(body), 4096); err == nil {
				t.Fatal("tool output or unrelated choice was accepted as an answer")
			}
		})
	}
	for _, fields := range []string{``, `"index":0,`} {
		body := fmt.Sprintf(`{"model":"wire","choices":[{%s"message":{"content":"4","function_call":null,"tool_calls":null},"finish_reason":"stop"}]}`, fields)
		if answer, _, _, err := parseProviderAnswer("openai-compatibility", []byte(body), 4096); err != nil || answer != "4" {
			t.Fatal("nullable unused tool fields rejected a valid answer", answer, err)
		}
	}
}

func TestCommercialChatStreamRejectsJoinedResponseIDs(t *testing.T) {
	for _, secondID := range []string{"second", "first", ""} {
		c := newCollector(4096)
		first := `{"id":"first","model":"wire","choices":[{"index":0,"delta":{"content":"5"}}]}`
		id := ""
		if secondID != "" {
			id = fmt.Sprintf(`"id":%q,`, secondID)
		}
		last := fmt.Sprintf(`{%s"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`, id)
		err := c.Feed([]byte("data: " + first + "\n\ndata: " + last + "\n\ndata: [DONE]\n\n"))
		if err == nil {
			err = c.End()
		}
		if (err != nil) != (secondID == "second") {
			t.Fatalf("second id %q: %v", secondID, err)
		}
	}
}

func commercialResponsesFixture(answer, details, firstID, lastID string) string {
	before := ""
	if firstID != "" {
		before = fmt.Sprintf("data: "+`{"type":"response.created","response":{"id":%q,"status":"in_progress","model":"a"}}`+"\n\n", firstID)
	}
	return before + fmt.Sprintf("data: "+`{"type":"response.completed","response":{"id":%q,"status":"completed","incomplete_details":%s,"model":"a","output":[{"type":"message","status":"completed","content":[{"type":"output_text","text":%q}]}]}}`+"\n\n", lastID, details, answer)
}

func TestCommercialContradictoryResponsesCannotMutateCredential(t *testing.T) {
	for _, mode := range []string{"incomplete details", "joined response IDs"} {
		for _, action := range []string{disableCredential, deleteCredential, "restore"} {
			t.Run(mode+"/"+action, func(t *testing.T) {
				f := managementTestFixture(t)
				policy := action
				if action == "restore" {
					policy = disableCredential
				}
				rule := f.rule(t, policy, true, action == "restore")
				if action == "restore" {
					f.answers["a"] = "5"
					if _, err := f.round(t, rule); err != nil || len(f.patches) != 1 {
						t.Fatal("failed to establish owned disable", err)
					}
				}
				answer, details, firstID := "5", "null", "first"
				if action == "restore" {
					answer = "4"
				}
				if mode == "incomplete details" {
					details, firstID = `{"reason":"max_output_tokens"}`, "second"
				}
				before := len(f.patches)
				f.upstreamBody = commercialResponsesFixture(answer, details, firstID, "second")
				runs, err := f.round(t, rule)
				if err != nil || len(runs) != 1 {
					t.Fatal("fixture round failed", err)
				}
				if len(f.patches) != before || f.deletes != 0 {
					t.Fatalf("contradictory response mutated CPA: patches=%v deletes=%d", f.patches, f.deletes)
				}
				for _, s := range runs[0].Samples {
					if s.ExecutionStatus == "completed" || s.QualityVerdict != "unknown" || s.UpstreamCondition != "" {
						t.Fatal("contradictory response became actionable evidence", s)
					}
				}
			})
		}
	}
}

func TestCommercialResponsesIdentityAllowsConsistentAndLegacyStreams(t *testing.T) {
	for _, first := range []string{"same", ""} {
		body := commercialResponsesFixture("4", "null", first, "same")
		if output, model, _, err := parseManagedResponses(body); err != nil || output != "4" || model != "a" {
			t.Fatal("valid Responses completion rejected", output, model, err)
		}
	}
}

func budgetResponseEvent(event, status, reason, model, output string) string {
	details := "null"
	if reason != "" {
		details = fmt.Sprintf(`{"reason":%q}`, reason)
	}
	return fmt.Sprintf(`data: {"type":%q,"response":{"id":"fixture-budget","model":%q,"status":%q,"incomplete_details":%s,"output":%s,"usage":{"input_tokens":13,"output_tokens":4096,"total_tokens":4109,"output_tokens_details":{"reasoning_tokens":4050}}}}`+"\n\n", event, model, status, details, output)
}

func budgetResponseText(text string) string {
	return fmt.Sprintf(`[{"type":"message","role":"assistant","phase":"final_answer","status":"incomplete","content":[{"type":"output_text","text":%q}]}]`, text)
}

func TestConfiguredCodexPartialResponses(t *testing.T) {
	const html = "<!doctype html><main><svg><circle r='5'/></svg>"
	const delta = "data: " + `{"type":"response.output_text.delta","delta":"fixture-delta-only"}` + "\n\n"
	limited := func(model, output string) string {
		return budgetResponseEvent("response.incomplete", "incomplete", "max_output_tokens", model, output)
	}
	valid := limited("wire", budgetResponseText(html))
	complete := budgetResponseEvent("response.completed", "completed", "", "wire", `[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"4"}]}]`)
	reasoning := `[{"type":"reasoning","summary":[{"type":"summary_text","text":"fixture-private-reasoning"}]}]`
	refusal := `[{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"4"},{"type":"refusal","refusal":"declined"}]}]`
	for _, tc := range []struct {
		name, body, output string
		limited            bool
	}{
		{"terminal HTML", valid, html, true},
		{"matching SSE event name", "event: response.incomplete\n" + valid, html, true},
		{"only reasoning", limited("wire", reasoning), "", true},
		{"no visible output", limited("wire", "[]"), "", true},
		{"secret in the partial answer", limited("wire", budgetResponseText("echo: single-key-one")), "", false},
		{"secret in model", limited("single-key-one", budgetResponseText(html)), "", false},
		{"wrong model", limited("not-wire", budgetResponseText(html)), "", false},
		{"missing model", limited("", budgetResponseText(html)), "", false},
		{"output exceeds 1024 bytes", limited("wire", budgetResponseText(strings.Repeat("界", 342))), "", false},
		{"refusal after answer text", limited("wire", refusal), "", false},
		{"other incomplete reason", budgetResponseEvent("response.incomplete", "incomplete", "content_filter", "wire", budgetResponseText(html)), "", false},
		{"incomplete event reporting completed status", budgetResponseEvent("response.incomplete", "completed", "max_output_tokens", "wire", budgetResponseText(html)), "", false},
		{"completed event reporting incomplete status", budgetResponseEvent("response.completed", "incomplete", "max_output_tokens", "wire", budgetResponseText(html)), "", false},
		{"ordinary completion with incomplete details", budgetResponseEvent("response.completed", "completed", "max_output_tokens", "wire", budgetResponseText(html)), "", false},
		{"SSE event name contradicts the JSON event", "event: response.completed\n" + valid, "", false},
		{"terminal response also reports an error", strings.Replace(valid, `"output":`, `"error":{"message":"single-key-one"},"output":`, 1), "", false},
		{"incomplete then completed", valid + complete, "", false},
		{"completed then incomplete", complete + valid, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			route := codexFixtureRoute(t, f)
			f.mu.Lock()
			f.responseBody = delta + tc.body + "data: [DONE]\n\n"
			f.mu.Unlock()
			sample := f.host.Execute(t.Context(), Execution{ObjectType: objectProvider, AuthID: route.id, AuthIndex: route.index,
				Provider: "codex", Model: "alias", Prompt: "Draw an offline SVG", ResponseLimit: 1024, Parameters: Parameters{Stream: true, MaxTokens: 4096}})
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.calls != 1 || f.attempts != 0 || f.lastRequest["model"] != "wire" || f.lastRequest["max_output_tokens"] != float64(4096) || f.lastRequest["max_tokens"] != nil {
				t.Fatal("the configured Responses request did not send the frozen model and output limit exactly once")
			}
			if sample.ExecutionStatus == "completed" || sample.QualityVerdict != "unknown" || sample.UpstreamCondition != "" || sample.Comparable || sample.Output != tc.output {
				t.Fatal("partial or unverified response was exposed as an answer or actionable evidence")
			}
			for _, forbidden := range []string{"single-key-one", "fixture-delta-only", "fixture-private-reasoning"} {
				if strings.Contains(fmt.Sprint(sample), forbidden) {
					t.Fatal("non-answer material was retained in the sample")
				}
			}
			if tc.limited {
				if sample.ExecutionStatus != "incomplete" || sample.Error != "" || sample.Reason != "response output token limit reached" || sample.ResponseModel != "wire" ||
					sample.Usage == nil || *sample.Usage != (Usage{Input: 13, Output: 4096, Total: 4109}) {
					t.Fatal("the authoritative stop reason, response model, or terminal usage was lost")
				}
			} else if sample.Reason == "response output token limit reached" || sample.ResponseModel != "" {
				t.Fatal("an unverified response unlocked token-limit attribution")
			}
		})
	}
}

func TestManagedCodexPartialResponsesRemainUnjudged(t *testing.T) {
	for _, tc := range []struct{ name, model, text string }{
		{"looks correct", "a", "4"}, {"looks incorrect", "a", "5"},
		{"private credential echoed", "a", "offline-upstream-secret"}, {"unrelated model", "other", "4"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := managementTestFixture(t)
			cfg := lifeConfig()
			cfg.AuthID, cfg.Provider = "one", "codex"
			cfg.Parameters = Parameters{MaxTokens: 4096, ReasoningEffort: "high"}
			rule, err := f.engine.SaveRule(t.Context(), Rule{Name: "Offline response budget", RunConfig: cfg, Action: deleteCredential, Enabled: true}, false)
			if err != nil {
				t.Fatal(err)
			}
			f.mu.Lock()
			f.upstreamBody = budgetResponseEvent("response.incomplete", "incomplete", "max_output_tokens", tc.model, budgetResponseText(tc.text))
			f.mu.Unlock()
			runs, err := f.round(t, rule)
			if err != nil || len(runs) != 1 || len(runs[0].Samples) != 1 || f.probes != 1 || f.deletes != 0 || len(f.patches) != 0 || runs[0].ActionStatus != "insufficient_evidence" {
				t.Fatalf("a truncated response must leave the rule without actionable evidence: %v", err)
			}
			sample := runs[0].Samples[0]
			if sample.ExecutionStatus == "completed" || sample.QualityVerdict != "unknown" || sample.AnswerMatch != "" || sample.UpstreamCondition != "" || sample.Comparable || sample.Output != "" ||
				strings.Contains(fmt.Sprint(sample), "offline-upstream-secret") {
				t.Fatal("the rule retained partial content or treated it as a judged answer")
			}
			if tc.model == "a" {
				if sample.ExecutionStatus != "incomplete" || sample.Reason != "response output token limit reached" ||
					sample.Usage == nil || *sample.Usage != (Usage{Input: 13, Output: 4096, Total: 4109}) {
					t.Fatal("the matching management probe lost its terminal reason or usage")
				}
			} else if sample.Reason == "response output token limit reached" || sample.ResponseModel != "" || sample.Usage != nil {
				t.Fatal("another model's stop reason, identity, or usage was attributed to this credential")
			}
		})
	}
}
