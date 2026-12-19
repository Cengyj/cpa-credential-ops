package quality

import (
	"fmt"
	"strings"
	"testing"
)

const responsePadding = `{"id":"msg_pad","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" ","annotations":[],"logprobs":[]}]}`

func paddedCompletion(items ...string) string {
	return strings.Replace(itemCompleteFrame, `"output":[]`, `"output":[`+strings.Join(items, ",")+`]`, 1)
}

func TestResponsesGatewayPadding(t *testing.T) {
	// Both observed wire shapes have a complete nonempty terminal output.
	// The timing event and the second progress event are not answer evidence.
	const progress = "event: response.in_progress\ndata: " + `{"type":"response.in_progress","response":{"id":"resp_demo","model":"wire","status":"in_progress","output":[]}}` + "\n\n"
	const timing = "event: sub2api.timing\ndata: " + `{"type":"sub2api.timing","delta":""}` + "\n\n"
	for _, tc := range []struct {
		name, preamble string
		count          int
	}{
		{"timing and one reasoning item", timing, 1},
		{"two reasoning items", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := []string{responsePadding}
			snapshot := strings.Replace(progress, `"output":[]`, `"output":[`+responsePadding+`]`, 1)
			body := tc.preamble + itemCreatedFrame + progress + itemDoneFrame(0, responsePadding) + snapshot
			for i := 1; i <= tc.count; i++ {
				reasoning := fmt.Sprintf(`{"id":"r%d","type":"reasoning","summary":[],"content":[]}`, i)
				items = append(items, reasoning)
				body += itemDoneFrame(i, reasoning)
			}
			items = append(items, itemFinalMessage)
			body += itemDoneFrame(len(items)-1, itemFinalMessage) + "event: response.completed\n" + paddedCompletion(items...)
			s := captureProvider(t, body, nil)
			requireCaptured(t, s, "provider", "sse", body)
			if s.ExecutionStatus != "completed" || s.Output != "21" || s.ResponseModel != "wire" ||
				s.Usage == nil || *s.Usage != (Usage{Input: 26, Output: 70, Total: 96}) || s.ResponseCapture.Diagnostic != "" {
				t.Fatalf("lost explicit answer after whitespace: status %q, output %q, diagnostic %q", s.ExecutionStatus, s.Output, s.ResponseCapture.Diagnostic)
			}
		})
	}
}

func TestResponsesIgnoreOnlyVerifiedPadding(t *testing.T) {
	change := func(item, before, after string) string { return strings.Replace(item, before, after, 1) }
	final := change(itemFinalMessage, `"21"`, `"  42\n"`)
	unphased := change(final, `"phase":"final_answer",`, "")
	blank := change(responsePadding, `"text":" "`, `"text":"\t\r\n"`)
	reasoning := `{"id":"r","type":"reasoning","summary":[]}`
	for _, tc := range []struct{ name, body string }{
		{"adjacent final", paddedCompletion(blank, final)},
		{"null phase", paddedCompletion(change(blank, `"role":`, `"phase":null,"role":`), final)},
		{"multipart padding", paddedCompletion(change(blank, `"content":[`, `"content":[{"type":"output_text","text":""},`), final)},
		{"recovered items", itemDoneFrame(0, blank) + itemDoneFrame(1, reasoning) + itemDoneFrame(2, final) + itemCompleteFrame},
		{"legacy answer preserves whitespace", paddedCompletion(unphased)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, _, _, err := parseManagedResponses(tc.body)
			if err != nil || got != "  42\n" {
				t.Fatalf("expected unchanged final text, got %q, %v", got, err)
			}
		})
	}
	for _, tc := range []struct{ name, prefix, answer string }{
		{"unphased answer after blank", blank, unphased},
		{"two real answers", change(blank, `"text":"\t\r\n"`, `"text":"5"`), final},
		{"nonblank second part", change(blank, `"content":[`, `"content":[{"type":"output_text","text":"5"},`), final},
		{"two explicit finals", change(blank, `"role":`, `"phase":"final_answer","role":`), final},
		{"blank after answer", final, blank},
		{"no content parts", `{"type":"message","role":"assistant","status":"completed","content":[]}`, final},
		{"no role on blank", change(blank, `"role":"assistant",`, ""), final},
		{"no role on final", blank, change(final, `"role":"assistant",`, "")},
		{"partial spacer", change(blank, "completed", "incomplete"), final},
		{"partial final", blank, change(final, "completed", "incomplete")},
		{"blank final", blank, change(final, `"  42\n"`, `""`)},
		{"tool before answer", change(blank, `"role":`, `"tool_calls":[{}],"role":`), final},
		{"refusal in padding", change(blank, `"text":`, `"refusal":"declined","text":`), final},
		{"partial padding part", change(blank, `"text":`, `"status":"incomplete","text":`), final},
		{"refusal on final", blank, change(final, `"role":`, `"refusal":"declined","role":`)},
		{"refusal in final part", blank, change(final, `"text":`, `"refusal":"declined","text":`)},
		{"conflicting phase", blank, change(final, `"text":`, `"phase":"commentary","text":`)},
		{"conflicting item identity", blank, change(final, `"role":`, `"response_id":"different","role":`)},
		{"missing text", change(blank, `"text":"\t\r\n"`, `"text":null`), final},
		{"duplicate item id", blank, change(final, "msg_demo", "msg_pad")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := paddedCompletion(tc.prefix, reasoning, tc.answer)
			if got, _, _, err := parseManagedResponses(body); err == nil {
				t.Fatalf("unconfirmed evidence became an answer: %q", got)
			}
		})
	}
}

func TestResponsesPaddingConflictsCannotChangeCredentials(t *testing.T) {
	const progress = "data: " + `{"type":"response.in_progress","response":{"id":"resp_demo","status":"in_progress","output":[]}}` + "\n\n"
	for _, action := range []string{disableCredential, deleteCredential, "restore"} {
		answer := "5"
		if action == "restore" {
			answer = "4"
		}
		final := strings.Replace(itemFinalMessage, "21", answer, 1)
		other := strings.Replace(responsePadding, `"text":" "`, `"text":"7"`, 1)
		terminal := paddedCompletion(responsePadding, final)
		frames := itemDoneFrame(0, responsePadding) + itemDoneFrame(1, final)
		for _, tc := range []struct{ name, body string }{
			{"terminal refusal", strings.Replace(terminal, `"error":null`, `"refusal":"blocked"`, 1)},
			{"terminal tool", strings.Replace(terminal, `"error":null`, `"tool_calls":[{}]`, 1)},
			{"reasoning refusal", paddedCompletion(responsePadding, `{"type":"reasoning","content":[{"type":"refusal","refusal":"blocked"}]}`, final)},
			{"reasoning answer", paddedCompletion(responsePadding, `{"type":"reasoning","phase":"final_answer","content":[{"type":"output_text","text":"7"}]}`, final)},
			{"refusal event", itemTestEvent(`{"type":"response.refusal.done","refusal":"declined"}`) + terminal},
			{"changed first message", itemDoneFrame(0, other) + itemDoneFrame(1, final) + terminal},
			{"changed final message", strings.Replace(frames, `"text":"`+answer+`"`, `"text":"7"`, 1) + terminal},
			{"changed progress", progress + itemDoneFrame(0, responsePadding) + strings.Replace(progress, `"output":[]`, `"output":[`+other+`]`, 1) + itemDoneFrame(1, final) + terminal},
			{"missing successful terminal", frames + itemEndFrame},
			{"conflicting parent", itemCreatedFrame + strings.Replace(strings.Replace(terminal, `"id":"resp_demo",`, "", 1), `"id":"msg_pad"`, `"id":"msg_pad","response_id":"another"`, 1)},
			{"hidden second message", strings.Replace(terminal, `"id":"msg_pad"`, `"id":"msg_pad","summary":[{"type":"refusal"}]`, 1)},
		} {
			t.Run(action+"/"+tc.name, func(t *testing.T) {
				f := managementTestFixture(t)
				cfg := lifeConfig()
				cfg.AuthID, cfg.Provider = "one", "codex"
				cfg.Parameters = Parameters{MaxTokens: 4096, ReasoningEffort: "high"}
				policy := action
				if action == "restore" {
					policy = disableCredential
				}
				rule, err := f.engine.SaveRule(t.Context(), Rule{Name: "Offline padding check", RunConfig: cfg, Action: policy, AutoRestore: action == "restore", Enabled: true}, false)
				if err != nil {
					t.Fatal(err)
				}
				if action == "restore" {
					f.answers["a"] = "5"
					if _, err := f.round(t, rule); err != nil || len(f.patches) != 1 || !f.entries["one"].Disabled {
						t.Fatal("could not establish an owned disable", err)
					}
				}
				before := len(f.patches)
				f.upstreamBody = strings.ReplaceAll(tc.body, `"wire"`, `"a"`)
				runs, err := f.round(t, rule)
				if err != nil || len(runs) != 1 || len(runs[0].Samples) != 1 || f.deletes != 0 || len(f.patches) != before {
					t.Fatal("unverified output changed a credential", err)
				}
				s := runs[0].Samples[0]
				if s.ExecutionStatus == "completed" || s.QualityVerdict != "unknown" || s.Output != "" || s.UpstreamCondition != "" {
					t.Fatalf("unverified output became actionable: %q %q", s.ExecutionStatus, s.QualityVerdict)
				}
			})
		}
	}
}
