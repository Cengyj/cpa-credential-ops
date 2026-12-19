package quality

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

const (
	itemCreatedFrame  = "data: " + `{"type":"response.created","response":{"id":"resp_demo","model":"wire","status":"in_progress"}}` + "\n\n"
	itemFinalMessage  = `{"id":"msg_demo","type":"message","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"21"}]}`
	itemCompleteFrame = "data: " + `{"type":"response.completed","response":{"id":"resp_demo","model":"wire","status":"completed","error":null,"incomplete_details":null,"output":[],"usage":{"input_tokens":26,"output_tokens":70,"total_tokens":96}}}` + "\n\n"
	itemEndFrame      = "data: [DONE]\n\n"
)

func itemDoneFrame(index int, item string) string {
	return fmt.Sprintf("data: "+`{"type":"response.output_item.done","response_id":"resp_demo","output_index":%d,"item":%s}`+"\n\n", index, item)
}

func TestResponsesConfirmedOutputItems(t *testing.T) {
	single := itemDoneFrame(0, itemFinalMessage)
	noParent := strings.Replace(single, `"response_id":"resp_demo",`, "", 1)
	first := itemDoneFrame(0, `{"type":"reasoning","id":"r1","summary":[{"text":"private-reasoning"}]}`)
	progress := itemDoneFrame(1, `{"id":"m1","type":"message","role":"assistant","status":"completed","phase":"commentary","content":[{"type":"output_text","text":"progress"}]}`)
	added := "data: " + `{"type":"response.output_item.added","output_index":2,"item":{"id":"msg_demo","type":"message","status":"in_progress","role":"assistant","content":[]}}` + "\n\n"
	part := "data: " + `{"type":"response.output_text.delta","item_id":"msg_demo","output_index":2,"content_index":0,"delta":"2"}` + "\n\n"
	textDone := "data: " + `{"type":"response.output_text.done","item_id":"msg_demo","output_index":2,"content_index":0,"text":"21"}` + "\n\n"
	partDone := "data: " + `{"type":"response.content_part.done","item_id":"msg_demo","output_index":2,"content_index":0,"part":{"type":"output_text","text":"21"}}` + "\n\n"
	terminal := strings.Replace(itemCompleteFrame, `"output":[]`, `"output":[`+itemFinalMessage+`]`, 1)
	different := itemDoneFrame(0, strings.Replace(itemFinalMessage, `"21"`, `"5"`, 1))
	for _, tc := range []struct{ name, body string }{
		{"empty output", itemCreatedFrame + single + itemCompleteFrame + itemEndFrame},
		{"omitted output", single + strings.Replace(itemCompleteFrame, `"output":[],`, "", 1)},
		{"item without repeated response id", noParent + itemCompleteFrame},
		{"separate reasoning and progress", itemCreatedFrame + first + progress + added + part + textDone + partDone + itemDoneFrame(2, itemFinalMessage) + itemCompleteFrame},
		{"authoritative nonempty terminal", different + terminal},
		{"explicit event names", "event: response.output_item.done\n" + single + "event: response.completed\n" + itemCompleteFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, model, usage, err := parseManagedResponses(tc.body)
			if err != nil || answer != "21" || model != "wire" || usage == nil || *usage != (Usage{Input: 26, Output: 70, Total: 96}) {
				t.Fatalf("missing or unverified answer or usage: %v", err)
			}
		})
	}
}

func TestResponsesRejectAmbiguousOutputItems(t *testing.T) {
	item := itemDoneFrame(0, itemFinalMessage)
	rewrite := func(v, before, after string) string { return strings.Replace(v, before, after, 1) }
	added := "data: " + `{"type":"response.output_item.added","output_index":0,"item":{"id":"other","type":"message","role":"assistant","status":"in_progress","content":[]}}` + "\n\n"
	delta := "data: " + `{"type":"response.output_text.delta","output_index":0,"item_id":"other","delta":"21"}` + "\n\n"
	refusal := "data: " + `{"type":"response.refusal.done","item_id":"msg_demo","output_index":0,"refusal":"declined"}` + "\n\n"
	partDone := "data: " + `{"type":"response.content_part.done","item_id":"msg_demo","output_index":0,"content_index":0,"part":{"type":"output_text","text":"5"}}` + "\n\n"
	wrong := itemDoneFrame(1, rewrite(itemFinalMessage, "msg_demo", "msg_other"))
	for _, tc := range []struct{ name, frames string }{
		{"missing completion", item + itemEndFrame},
		{"delta only", delta + itemCompleteFrame},
		{"sentinel before completion", item + itemEndFrame + itemCompleteFrame},
		{"after completion", itemCompleteFrame + item},
		{"failed", item + "data: " + `{"type":"response.failed"}` + "\n\n" + itemCompleteFrame},
		{"non-token incomplete", item + rewrite(itemCompleteFrame, "response.completed", "response.incomplete")},
		{"terminal error", item + rewrite(itemCompleteFrame, `"error":null`, `"error":{"code":"synthetic"}`)},
		{"terminal partial", item + rewrite(itemCompleteFrame, `"incomplete_details":null`, `"incomplete_details":{"reason":"max_output_tokens"}`)},
		{"no terminal identity", item + rewrite(itemCompleteFrame, `"id":"resp_demo",`, "")},
		{"missing terminal model", item + rewrite(itemCompleteFrame, `"model":"wire",`, "")},
		{"null output", item + rewrite(itemCompleteFrame, `"output":[]`, `"output":null`)},
		{"malformed output", item + rewrite(itemCompleteFrame, `"output":[]`, `"output":{}`)},
		{"nonempty reasoning-only terminal", item + rewrite(itemCompleteFrame, `"output":[]`, `"output":[{"type":"reasoning"}]`)},
		{"changed parent response", rewrite(item, "resp_demo", "other") + itemCompleteFrame},
		{"changed response model", rewrite(itemCreatedFrame, "wire", "different") + item + itemCompleteFrame},
		{"changed item response", rewrite(item, `"id":"msg_demo"`, `"id":"msg_demo","response_id":"other"`) + itemCompleteFrame},
		{"changed item model", rewrite(item, `"id":"msg_demo"`, `"id":"msg_demo","model":"other"`) + itemCompleteFrame},
		{"item from another addition", added + item + itemCompleteFrame},
		{"item from another delta", delta + item + itemCompleteFrame},
		{"item changed role", rewrite(rewrite(added, "other", "msg_demo"), "assistant", "user") + item + itemCompleteFrame},
		{"item changed phase", rewrite(rewrite(added, "other", "msg_demo"), `"content":[]`, `"phase":"commentary","content":[]`) + item + itemCompleteFrame},
		{"conflicting completed part", partDone + item + itemCompleteFrame},
		{"extra completed part", rewrite(partDone, `"content_index":0`, `"content_index":1`) + item + itemCompleteFrame},
		{"late delta", item + "data: " + `{"type":"response.output_text.delta","delta":"5"}` + "\n\n" + itemCompleteFrame},
		{"earlier failed status", rewrite(itemCreatedFrame, "in_progress", "failed") + item + itemCompleteFrame},
		{"addition without completion", item + rewrite(added, `"output_index":0`, `"output_index":1`) + itemCompleteFrame},
		{"missing index", rewrite(item, `"output_index":0,`, "") + itemCompleteFrame},
		{"string index", rewrite(item, `"output_index":0`, `"output_index":"0"`) + itemCompleteFrame},
		{"arbitrary index", rewrite(item, `"output_index":0`, `"output_index":9999999999999999999`) + itemCompleteFrame},
		{"duplicate index", item + item + itemCompleteFrame},
		{"gap", wrong + itemCompleteFrame},
		{"duplicate item id", itemDoneFrame(0, `{"type":"reasoning","id":"msg_other"}`) + wrong + itemCompleteFrame},
		{"multiple final answers", item + wrong + itemCompleteFrame},
		{"reasoning after final answer", item + itemDoneFrame(1, `{"type":"reasoning","id":"r2"}`) + itemCompleteFrame},
		{"no message status", rewrite(item, `"status":"completed",`, "") + itemCompleteFrame},
		{"incomplete message", rewrite(item, `"status":"completed"`, `"status":"incomplete"`) + itemCompleteFrame},
		{"foreign role", rewrite(item, "assistant", "user") + itemCompleteFrame},
		{"unconfirmed role", rewrite(item, `"role":"assistant",`, "") + itemCompleteFrame},
		{"commentary only", rewrite(item, "final_answer", "commentary") + itemCompleteFrame},
		{"refused content", rewrite(item, "output_text", "refusal") + itemCompleteFrame},
		{"refused part with text", rewrite(item, `"text":"21"`, `"text":"21","refusal":"declined"`) + itemCompleteFrame},
		{"blank final message", rewrite(item, `"text":"21"`, `"text":"  "`) + itemCompleteFrame},
		{"refused event", refusal + item + itemCompleteFrame},
		{"duplicate field", rewrite(item, `"text":"21"`, `"text":"21","text":"5"`) + itemCompleteFrame},
		{"tool", itemDoneFrame(0, `{"type":"function_call","status":"completed"}`) + wrong + itemCompleteFrame},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, model, usage, err := parseManagedResponses(tc.frames)
			if err == nil || answer != "" || model != "" || usage != nil {
				t.Fatal("unconfirmed item supplied evidence")
			}
		})
	}
}

func TestResponsesItemsNeverPromoteTokenLimitedTerminal(t *testing.T) {
	limited := budgetResponseEvent("response.incomplete", "incomplete", "max_output_tokens", "wire", "[]")
	body := strings.Replace(itemDoneFrame(0, itemFinalMessage), "resp_demo", "fixture-budget", 1) + limited
	answer, model, usage, err := parseManagedResponses(body)
	if !errors.Is(err, errResponseTokenLimit) || answer != "" || model != "wire" || usage == nil || usage.Output != 4096 {
		t.Fatal("a completed item overrode the terminal output limit")
	}
}

func TestProviderProbeChecksRecoveredAnswerBeforeUse(t *testing.T) {
	body := itemCreatedFrame + itemDoneFrame(0, itemFinalMessage) + itemCompleteFrame + itemEndFrame
	for _, tc := range []struct{ name, body, status, text string }{
		{"valid", body, "completed", "21"},
		{"unmatched model", strings.ReplaceAll(body, `"wire"`, `"other"`), "incomplete", ""},
		{"hidden secret", strings.Replace(body, `"21"`, `"single-key-one"`, 1), "incomplete", ""},
		{"conflicting output", itemDoneFrame(0, itemFinalMessage) + body, "incomplete", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			before := f.codexSnapshot("single-key-one")
			f.mu.Lock()
			f.responseBody = tc.body
			f.mu.Unlock()
			s := f.host.Execute(t.Context(), Execution{
				ObjectType: objectProvider, AuthID: before.AuthID, AuthIndex: before.AuthIndex, Provider: before.Provider,
				IdentityVersion: before.providerIdentityVersion(), Source: "scheduled_probe", ManagedProbe: &before,
				Model: "alias", Prompt: "Offline answer", Parameters: Parameters{Stream: true, MaxTokens: 4096, ReasoningEffort: "high"},
			})
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.calls != 1 || f.attempts != 0 || f.writes != 0 || s.ExecutionStatus != tc.status || s.Output != tc.text || s.UpstreamCondition != "" || s.QualityVerdict != "unknown" ||
				(s.ExecutionStatus == "completed") != (s.Usage != nil && s.ResponseModel == "wire" && s.Evidence.ResolvedModel == "wire") {
				t.Fatalf("unexpected probe status or evidence: %s", s.ExecutionStatus)
			}
		})
	}
}

func itemTestEvent(body string) string {
	return "data: " + body + "\n\n"
}

func TestResponsesItemStandardEventSequence(t *testing.T) {
	progress := itemTestEvent(`{"type":"response.in_progress","response":{"id":"resp_demo","status":"in_progress","output":[]}}`)
	summary := itemTestEvent(`{"type":"response.output_item.added","output_index":0,"item":{"id":"r","type":"reasoning","status":"in_progress","summary":[]}}`) +
		itemTestEvent(`{"type":"response.reasoning_summary_part.added","item_id":"r","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":""}}`) +
		itemTestEvent(`{"type":"response.reasoning_summary_text.delta","item_id":"r","output_index":0,"summary_index":0,"delta":"synthetic"}`) +
		itemTestEvent(`{"type":"response.reasoning_summary_text.done","item_id":"r","output_index":0,"summary_index":0,"text":"synthetic"}`) +
		itemTestEvent(`{"type":"response.reasoning_summary_part.done","item_id":"r","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":"synthetic"}}`)
	reasoning := itemTestEvent(`{"type":"response.reasoning_text.delta","item_id":"r","output_index":0,"content_index":0,"delta":"private"}`) +
		itemTestEvent(`{"type":"response.reasoning_text.done","item_id":"r","output_index":0,"content_index":0,"text":"private"}`) +
		itemDoneFrame(0, `{"id":"r","type":"reasoning","summary":[{"type":"summary_text","text":"synthetic"}]}`)
	message := itemTestEvent(`{"type":"response.output_item.added","output_index":1,"item":{"type":"message","id":"msg_demo","role":"assistant","status":"in_progress","content":[]}}`) +
		itemTestEvent(`{"type":"response.content_part.added","item_id":"msg_demo","output_index":1,"content_index":0,"part":{"type":"output_text","text":""}}`) +
		itemTestEvent(`{"type":"response.output_text.delta","item_id":"msg_demo","output_index":1,"content_index":0,"delta":"2"}`) +
		itemTestEvent(`{"type":"keepalive"}`) +
		itemTestEvent(`{"type":"response.output_text.delta","item_id":"msg_demo","output_index":1,"content_index":0,"delta":"1"}`) +
		itemTestEvent(`{"type":"response.output_text.annotation.added","item_id":"msg_demo","output_index":1,"content_index":0,"annotation_index":0,"annotation":{"type":"url_citation","start_index":0,"end_index":1}}`) +
		itemTestEvent(`{"type":"response.output_text.done","item_id":"msg_demo","output_index":1,"content_index":0,"text":"21"}`) +
		itemTestEvent(`{"type":"response.content_part.done","item_id":"msg_demo","output_index":1,"content_index":0,"part":{"type":"output_text","text":"21"}}`) +
		itemDoneFrame(1, itemFinalMessage)
	body := itemCreatedFrame + progress + itemTestEvent(`{"type":"response.metadata"}`) + summary + reasoning + message + itemCompleteFrame + itemEndFrame
	answer, model, usage, err := parseManagedResponses(body)
	if err != nil || answer != "21" || model != "wire" || usage == nil || usage.Total != 96 {
		t.Fatalf("valid reasoning and answer sequence was rejected or mixed: %v", err)
	}
}

func TestResponsesItemsRejectConflictingEvents(t *testing.T) {
	item := itemDoneFrame(0, itemFinalMessage)
	added := itemTestEvent(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_demo","type":"message","role":"assistant","status":"in_progress","content":[]}}`)
	part := itemTestEvent(`{"type":"response.content_part.added","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`)
	delta := itemTestEvent(`{"type":"response.output_text.delta","output_index":0,"item_id":"msg_demo","content_index":0,"delta":"2"}`)
	textDone := itemTestEvent(`{"type":"response.output_text.done","output_index":0,"content_index":0,"text":"21"}`)
	partDone := itemTestEvent(`{"type":"response.content_part.done","output_index":0,"content_index":0,"part":{"type":"output_text","text":"21"}}`)
	annotation := itemTestEvent(`{"type":"response.output_text.annotation.added","output_index":0,"content_index":0,"annotation":{"type":"url_citation"}}`)
	reasoning := itemTestEvent(`{"type":"response.reasoning_summary_text.delta","item_id":"msg_demo","output_index":0,"summary_index":0,"delta":"private"}`)
	for _, tc := range []struct{ name, frames string }{
		{"new creation mid item", delta + itemCreatedFrame + item},
		{"duplicate creation", itemCreatedFrame + itemCreatedFrame + item},
		{"late in progress", item + itemTestEvent(`{"type":"response.in_progress"}`)},
		{"late metadata with item", item + itemTestEvent(`{"type":"response.metadata","item_id":"msg_demo"}`)},
		{"unexpected new event", itemTestEvent(`{"type":"response.future_tool.delta"}`) + item},
		{"unknown output event", itemTestEvent(`{"type":"response.future_tool.done","output_index":0}`) + item},
		{"queued after progress", itemTestEvent(`{"type":"response.in_progress"}`) + itemTestEvent(`{"type":"response.queued"}`) + item},
		{"contradictory lifecycle status", strings.Replace(itemCreatedFrame, "in_progress", "completed", 1) + item},
		{"earlier lifecycle output", strings.Replace(itemCreatedFrame, `"status":"in_progress"`, `"status":"in_progress","output":[{"type":"refusal"}]`, 1) + item},
		{"reasoning followed by message", reasoning + item},
		{"reasoning after message added", added + reasoning + item},
		{"message event in reasoning", delta + itemDoneFrame(0, `{"type":"reasoning","id":"msg_demo"}`) + itemDoneFrame(1, strings.Replace(itemFinalMessage, "msg_demo", "m2", 1))},
		{"reasoning summary refusal", itemDoneFrame(0, `{"id":"r","type":"reasoning","summary":[{"type":"summary_text","text":"x","refusal":"declined"}]}`) + itemDoneFrame(1, itemFinalMessage)},
		{"reasoning summary with message phase", itemDoneFrame(0, `{"id":"r","type":"reasoning","summary":[{"type":"summary_text","text":"x","phase":"final_answer"}]}`) + itemDoneFrame(1, itemFinalMessage)},
		{"duplicate added", added + added + item},
		{"late added", delta + added + item},
		{"part added twice", part + part + item},
		{"part added after delta", delta + part + item},
		{"part refused at creation", strings.Replace(part, `"text":""`, `"text":"","refusal":"declined"`, 1) + item},
		{"part phase differs from final", strings.Replace(partDone, `"text":"21"`, `"text":"21","phase":"commentary"`, 1) + item},
		{"part status failed", strings.Replace(partDone, `"text":"21"`, `"text":"21","status":"failed"`, 1) + item},
		{"duplicate part completion", partDone + partDone + item},
		{"duplicate text completion", textDone + textDone + item},
		{"part completed before text", partDone + textDone + item},
		{"delta after completed text", textDone + delta + item},
		{"annotation after completed part", partDone + annotation + item},
		{"annotation after completed item", item + annotation},
		{"delta contradicts message", strings.Replace(delta, `"2"`, `"5"`, 1) + item},
		{"missing delta index", strings.Replace(delta, `"content_index":0,`, "", 1) + item},
		{"sparse part index", strings.Replace(delta, `"content_index":0`, `"content_index":2`, 1) + item},
		{"unknown item phase", strings.Replace(added, `"content":[]`, `"phase":"pending","content":[]`, 1) + item},
		{"failed done event", strings.Replace(item, `"output_index":0`, `"output_index":0,"status":"failed"`, 1)},
		{"refusal in done message", strings.Replace(item, `"text":"21"`, `"text":"21","refusal":"declined"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer, model, usage, err := parseManagedResponses(tc.frames + itemCompleteFrame)
			if err == nil || answer != "" || model != "" || usage != nil {
				t.Fatal("conflicting intermediate event became answer evidence")
			}
		})
	}
	// A successful server-provided terminal message is independently usable.
	terminal := strings.Replace(itemCompleteFrame, `"output":[]`, `"output":[`+itemFinalMessage+`]`, 1)
	answer, _, _, err := parseManagedResponses(reasoning + item + terminal)
	if err != nil || answer != "21" {
		t.Fatalf("rejected authoritative terminal answer: %v", err)
	}
}

func TestAmbiguousStreamedItemsCannotTriggerRuleHandling(t *testing.T) {
	wrong := itemDoneFrame(0, strings.Replace(itemFinalMessage, `"21"`, `"5"`, 1))
	added := itemTestEvent(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_demo","type":"message","role":"assistant","status":"in_progress","content":[]}}`)
	for _, tc := range []struct{ name, frames string }{
		{"duplicate item", wrong + wrong},
		{"created after anonymous item", strings.Replace(wrong, `"response_id":"resp_demo",`, "", 1) + itemCreatedFrame},
		{"tool arguments then message", itemTestEvent(`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"msg_demo","arguments":"{}"}`) + wrong},
		{"incomplete addition", strings.Replace(added, "in_progress", "incomplete", 1) + wrong},
		{"refused addition", strings.Replace(added, `"content":[]`, `"content":[{"type":"refusal","refusal":"blocked"}]`, 1) + wrong},
		{"refused part", itemTestEvent(`{"type":"response.content_part.done","output_index":0,"item_id":"msg_demo","content_index":0,"part":{"type":"output_text","text":"5","refusal":"blocked"}}`) + wrong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := managementTestFixture(t)
			cfg := lifeConfig()
			cfg.AuthID, cfg.Provider, cfg.Models = "one", "codex", []string{"a"}
			cfg.Parameters = Parameters{MaxTokens: 4096, ReasoningEffort: "high"}
			rule, err := f.engine.SaveRule(t.Context(), Rule{Name: "offline mock", RunConfig: cfg, Action: deleteCredential, Enabled: true}, false)
			if err != nil {
				t.Fatal(err)
			}
			f.upstreamBody = strings.ReplaceAll(tc.frames+itemCompleteFrame, `"wire"`, `"a"`)
			runs, err := f.round(t, rule)
			if err != nil || len(runs) != 1 || len(runs[0].Samples) != 1 || f.probes != 1 || f.deletes != 0 || len(f.patches) != 0 || runs[0].ActionStatus != "insufficient_evidence" {
				t.Fatalf("contradictory answer changed credential handling: %v", err)
			}
			s := runs[0].Samples[0]
			if s.ExecutionStatus == "completed" || s.QualityVerdict != "unknown" || s.Output != "" || s.UpstreamCondition != "" {
				t.Fatal("ambiguous output became answer evidence")
			}
		})
	}
}
