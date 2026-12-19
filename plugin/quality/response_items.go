package quality

import (
	"strconv"
	"strings"

	"github.com/MoeForge/moego/ojson"
)

// responseItems is a fallback only. A nonempty terminal output is authoritative
// even when an older endpoint sends incomplete intermediate metadata.
type responseItems struct {
	completed         []ojson.Result
	ids               map[string]bool
	pending           *pendingResponseItem
	responseID, model string
	lifecycle         string
	sawDone, invalid  bool
}

type pendingResponseItem struct {
	id, kind, phase  string
	content, summary []responseTextPart
}

type responseTextPart struct {
	delta              []byte
	text               string
	textDone, partDone bool
}

func (r *responseItems) observe(kind string, event ojson.Result) {
	if kind == "response.output_item.done" {
		r.sawDone = true
	}
	if !r.invalid {
		r.invalid = !r.accept(kind, event)
	}
}

func (r *responseItems) accept(kind string, event ojson.Result) bool {
	if !observeResponseIdentity(event.Get("model"), &r.model) || hasResponseItemProblem(event) {
		return false
	}
	switch kind {
	case "response.created", "response.queued", "response.in_progress", "response.completed",
		"codex.rate_limits", "codex.response.metadata", "response.metadata", "keepalive", "ping":
		return r.control(kind, event)
	}

	// An item may span many events, but a new position cannot precede
	// completion of the previous one. Never allocate from a wire index.
	index := event.Get("output_index")
	done := strings.HasSuffix(kind, ".done")
	if index.Type != ojson.Number || index.Raw != strconv.Itoa(len(r.completed)) ||
		event.Get("response").Exists() || !responseStatusMatches(event, done) {
		return false
	}
	if r.pending == nil {
		r.pending = &pendingResponseItem{}
	}
	p := r.pending
	if !observeResponseIdentity(event.Get("item_id"), &p.id) || !p.observeMessageFields(event) {
		return false
	}
	if kind != "response.output_item.added" && kind != "response.output_item.done" {
		return !event.Get("item").Exists() && p.observePart(kind, event)
	}

	item := event.Get("item")
	if event.Get("part").Exists() || event.Get("content_index").Exists() || event.Get("summary_index").Exists() ||
		!item.IsObject() || hasResponseItemProblem(item) || !responseStatusMatches(item, done) ||
		!observeResponseIdentity(item.Get("id"), &p.id) ||
		!observeResponseIdentity(item.Get("response_id"), &r.responseID) ||
		!observeResponseIdentity(item.Get("model"), &r.model) || !p.observeMessageFields(item) {
		return false
	}
	itemType := item.Get("type").String()
	if !done && p.kind != "" || !p.expectKind(itemType) {
		return false
	}
	if itemType == "message" {
		if item.Get("summary").Exists() || !p.matchesParts(item.Get("content"), p.content, "output_text", done) {
			return false
		}
		if done && (item.Get("role").String() != "assistant" || item.Get("status").String() != "completed" ||
			item.Get("phase").String() != p.phase) {
			return false
		}
	} else if !p.matchesParts(item.Get("content"), p.content, "reasoning_text", done) ||
		!p.matchesParts(item.Get("summary"), p.summary, "summary_text", done) {
		return false
	}
	if !done {
		return true
	}
	if p.id != "" {
		if item.Get("id").String() != p.id || r.ids[p.id] {
			return false
		}
		if r.ids == nil {
			r.ids = make(map[string]bool)
		}
		r.ids[p.id] = true
	}
	r.completed = append(r.completed, item)
	r.pending = nil
	return true
}

// Lifecycle events cannot reset the response after an unlabelled item. Only
// recognized metadata and heartbeat events may be interleaved with output.
func (r *responseItems) control(kind string, event ojson.Result) bool {
	for _, key := range []string{"output_index", "item_id", "item", "content_index", "summary_index", "part", "delta", "phase", "role"} {
		if event.Get(key).Exists() {
			return false
		}
	}
	response := event.Get("response")
	if response.Exists() && (!response.IsObject() || hasResponseItemProblem(response)) {
		return false
	}
	if kind != "response.completed" {
		if output := response.Get("output"); output.Exists() && (!output.IsArray() || output.Get("0").Exists()) {
			return false
		}
	}
	switch kind {
	case "response.created", "response.queued", "response.in_progress":
		if r.pending != nil || len(r.completed) != 0 || r.lifecycle == "response.in_progress" ||
			r.lifecycle == kind || kind == "response.created" && r.lifecycle != "" {
			return false
		}
		r.lifecycle = kind
	case "response.completed":
	default:
		return !event.Get("status").Exists() && !response.Get("status").Exists()
	}
	for _, value := range []ojson.Result{event, response} {
		if status := value.Get("status"); status.Exists() {
			if kind == "response.created" {
				if status.String() != "queued" && status.String() != "in_progress" {
					return false
				}
			} else if status.String() != strings.TrimPrefix(kind, "response.") {
				return false
			}
		}
	}
	return true
}

func responseStatusMatches(value ojson.Result, done bool) bool {
	status := value.Get("status")
	return !status.Exists() || done && status.String() == "completed" || !done && status.String() == "in_progress"
}

func (p *pendingResponseItem) observeMessageFields(value ojson.Result) bool {
	if role := value.Get("role"); role.Exists() && role.String() != "assistant" {
		return false
	}
	phase := value.Get("phase")
	if phase.Exists() && phase.Raw != "null" &&
		(p.kind == "reasoning" || phase.String() != "commentary" && phase.String() != "final_answer") {
		return false
	}
	return observeResponseIdentity(phase, &p.phase)
}

func (p *pendingResponseItem) expectKind(kind string) bool {
	if kind != "message" && kind != "reasoning" || p.kind != "" && p.kind != kind || kind == "reasoning" && p.phase != "" {
		return false
	}
	p.kind = kind
	return true
}

// Deltas are corroborating prefixes only. A complete item is always required,
// and the text and content-part closing events must agree when both are sent.
func (p *pendingResponseItem) observePart(kind string, event ojson.Result) bool {
	parts, index := &p.content, event.Get("content_index")
	part := event.Get("part")
	itemType, partType := "message", "output_text"
	switch kind {
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done",
		"response.reasoning_summary_text.delta", "response.reasoning_summary_text.done":
		if index.Exists() {
			return false
		}
		parts, index = &p.summary, event.Get("summary_index")
		itemType, partType = "reasoning", "summary_text"
	case "response.reasoning_text.delta", "response.reasoning_text.done":
		itemType, partType = "reasoning", "reasoning_text"
	case "response.content_part.added", "response.content_part.done":
		if part.Get("type").String() == "reasoning_text" {
			itemType, partType = "reasoning", "reasoning_text"
		}
	case "response.output_text.delta", "response.output_text.done", "response.output_text.annotation.added":
	default:
		return false
	}
	if partType != "summary_text" && event.Get("summary_index").Exists() || !p.expectKind(itemType) {
		return false
	}
	isPart := strings.Contains(kind, "_part.")
	if isPart != part.Exists() || isPart && (part.Get("type").String() != partType ||
		hasResponseItemProblem(part) || !responseStatusMatches(part, strings.HasSuffix(kind, ".done")) ||
		!p.observeMessageFields(part)) {
		return false
	}
	i, err := strconv.Atoi(index.Raw)
	if err != nil || index.Type != ojson.Number || i < 0 || i > len(*parts) || index.Raw != strconv.Itoa(i) {
		return false
	}
	if i == len(*parts) {
		if i > 0 && !(*parts)[i-1].closed() {
			return false
		}
		*parts = append(*parts, responseTextPart{})
	} else if i != len(*parts)-1 || isPart && strings.HasSuffix(kind, ".added") {
		return false
	}
	return (*parts)[i].observe(kind, event, part)
}

func (current *responseTextPart) observe(kind string, event, part ojson.Result) bool {
	switch {
	case kind == "response.output_text.annotation.added":
		annotation := event.Get("annotation")
		return !current.closed() && annotation.IsObject() && !hasResponseItemProblem(annotation)
	case strings.HasSuffix(kind, ".delta"):
		delta := event.Get("delta")
		if current.closed() || delta.Type != ojson.String {
			return false
		}
		current.delta = append(current.delta, delta.String()...)
		return true
	case strings.HasSuffix(kind, ".added"):
		text := part.Get("text")
		return !text.Exists() || text.Type == ojson.String && text.String() == ""
	default:
		text := event.Get("text")
		if part.Exists() {
			text = part.Get("text")
		}
		if current.partDone || !part.Exists() && current.textDone || text.Type != ojson.String || !current.matches(text.String()) {
			return false
		}
		current.text = text.String()
		current.partDone = part.Exists()
		current.textDone = true
		return true
	}
}

func (part *responseTextPart) closed() bool {
	return part.textDone || part.partDone
}

func (part *responseTextPart) matches(text string) bool {
	if part.closed() {
		return part.text == text
	}
	return strings.HasPrefix(text, string(part.delta))
}

func (p *pendingResponseItem) matchesParts(value ojson.Result, parts []responseTextPart, expected string, done bool) bool {
	// Reasoning records can omit text entirely. They occupy a position only.
	if !value.Exists() {
		return !done || expected != "output_text"
	}
	if !value.IsArray() {
		return false
	}
	content := value.Array()
	if len(parts) > len(content) {
		return false
	}
	for i, part := range content {
		partType, text := part.Get("type"), part.Get("text")
		if !part.IsObject() || hasResponseItemProblem(part) || !responseStatusMatches(part, done) ||
			!p.observeMessageFields(part) || partType.String() != expected && (expected == "output_text" || partType.Exists()) {
			return false
		}
		if text.Type != ojson.String || !done && text.String() != "" || i < len(parts) && !parts[i].matches(text.String()) {
			return false
		}
	}
	return true
}

func hasResponseItemProblem(value ojson.Result) bool {
	for _, key := range []string{"error", "incomplete_details", "refusal", "tool_calls", "tool_call", "function_call", "arguments", "call_id"} {
		if v := value.Get(key); v.Exists() && v.Raw != "null" {
			return true
		}
	}
	return false
}

// The main parser already enforces response.id, response_id and response.model
// consistency across all frames. Item events need not repeat the response ID.
func (r *responseItems) confirmed(terminal ojson.Result) bool {
	if r.invalid || r.pending != nil || len(r.completed) == 0 || r.completed[len(r.completed)-1].Get("type").String() != "message" {
		return false
	}
	id, model := terminal.Get("id"), terminal.Get("model")
	return id.Type == ojson.String && strings.TrimSpace(id.String()) != "" &&
		model.Type == ojson.String && strings.TrimSpace(model.String()) != "" &&
		observeResponseIdentity(id, &r.responseID) && observeResponseIdentity(model, &r.model)
}
