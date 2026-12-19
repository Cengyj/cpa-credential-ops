package quality

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
	"github.com/MoeForge/moego/regexp"
)

// A decoded string can itself contain an HTTP header, a pasted key or private
// reasoning. Do not persist such a response when its boundaries are ambiguous.
var unsafeResponseText = regexp.MustCompile(`(?i)(\bbearer[ \t]+[a-z0-9._~+/=-]{4,}|\bbasic[ \t]+[a-z0-9+/]{16,}={0,2}|\bsk-[a-z0-9_-]{12,}|\beyJ[a-z0-9_-]{8,}\.[a-z0-9_-]+\.[a-z0-9_-]+|(?:authorization|cookie|\btoken|\bsecret|x-amz-(?:signature|credential|security-token)|api[-_ ]?key|(?:access|auth|id|refresh|session)[-_ ]?token|password|client[-_ ]?secret|management[-_ ]?key|session[-_ ]?id|encrypted[-_ ]?content|reasoning[-_ ]?content)["']?\s*[:=]|<\s*/?\s*(?:think|thinking|reasoning)\b|-----BEGIN [A-Z ]*PRIVATE KEY-----|://[^/\s]+:[^/\s]+@)`)

// Malformed JSON and other unstructured data cannot be reliably traversed.
// Preserve ordinary broken frames verbatim, but fail closed for ambiguous
// escapes, echoed request envelopes or private reasoning fields.
var unsafeBrokenFrame = regexp.MustCompile(`(?i)(\\(?:u[0-9a-f]{0,4}|x|")|reasoning[_\.]|["'](?:reasoning|thinking|thought|summary_text|analysis)["'])`)
var responseStringKey = regexp.MustCompile(`["']([a-zA-Z0-9_ -]{1,64})["']\s*:`)

// Upstream error messages sometimes contain a second, serialized request or
// response. Apply the same field policy to nested strings and broken frames.
func embeddedPrivateResponse(text string) bool {
	if !strings.ContainsAny(text, "\"'") || !strings.Contains(text, ":") {
		return false
	}
	for {
		match := responseStringKey.FindStringSubmatchIndex(text)
		if match == nil {
			return false
		}
		if hiddenResponseField(responseField(text[match[2]:match[3]])) {
			return true
		}
		text = text[match[1]:]
	}
}

type responseFilter struct {
	raw                     string
	out, decoded, fragments strings.Builder
	offset                  int
	privateEvent            bool
}

func filterResponse(raw string, records []int, guard func(string) bool) (string, bool) {
	f := responseFilter{raw: raw}
	start := 0
	for _, end := range records {
		if end <= start || end > len(raw) || !f.block(start, end) {
			return "", false
		}
		start = end
	}
	if start < len(raw) && !f.block(start, len(raw)) {
		return "", false
	}
	clean := raw
	if f.offset != 0 {
		f.out.WriteString(raw[f.offset:])
		clean = f.out.String()
	}
	// Check the literal bytes, decoded string values, and contiguous streamed
	// answer fragments. A secret may be JSON-escaped or span multiple events.
	if guard(clean) || guard(f.decoded.String()) || guard(f.fragments.String()) ||
		unsafeResponseText.MatchString(f.decoded.String()) || unsafeResponseText.MatchString(f.fragments.String()) ||
		embeddedPrivateResponse(f.decoded.String()) || embeddedPrivateResponse(f.fragments.String()) {
		return "", false
	}
	return clean, true
}

func (f *responseFilter) block(start, end int) bool {
	raw := f.raw[start:end]
	if ojson.Valid(raw) {
		return f.value(ojson.Parse(raw), start, 0, "", f.privateEvent)
	}
	for start < end {
		line := f.raw[start:end]
		n := len(line)
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line, n = line[:i], i+1
		}
		if !f.line(line, start) {
			return false
		}
		start += n
	}
	return true
}

func (f *responseFilter) line(line string, base int) bool {
	s := strings.TrimLeft(line, " \t\r")
	base += len(line) - len(s)
	if s == "" {
		f.privateEvent = false
		return true
	}
	if name, ok := strings.CutPrefix(s, "event:"); ok {
		f.privateEvent = privateResponseType(strings.TrimSpace(name))
		return !unsafeResponseText.MatchString(s) && !strings.Contains(s, "\\")
	}
	if data, ok := strings.CutPrefix(s, "data:"); ok {
		base += len("data:")
		s = data
	}
	if strings.TrimSpace(s) == "[DONE]" {
		return true
	}
	if ojson.Valid(s) {
		return f.value(ojson.Parse(s), base, 0, "", f.privateEvent)
	}
	if f.privateEvent || unsafeResponseText.MatchString(s) || unsafeBrokenFrame.MatchString(s) || embeddedPrivateResponse(s) {
		return false
	}
	f.decoded.WriteString(s)
	f.decoded.WriteByte('\n')
	return true
}

func privateResponseType(kind string) bool {
	kind = strings.ToLower(kind)
	return strings.Contains(kind, "reasoning") || strings.Contains(kind, "thinking") ||
		kind == "summary_text" || kind == "thought" || kind == "analysis" || kind == "input_text" ||
		strings.Contains(kind, "function_call_arguments")
}

var responseFieldNormalizer = strings.NewReplacer("-", "", "_", "", " ", "")

func responseField(key string) string {
	return responseFieldNormalizer.Replace(strings.ToLower(key))
}

func hiddenResponseField(key string) bool {
	if strings.HasSuffix(key, "apikey") || strings.HasSuffix(key, "authtoken") || strings.HasSuffix(key, "sessiontoken") ||
		strings.HasSuffix(key, "accesstoken") || strings.HasSuffix(key, "refreshtoken") || strings.HasSuffix(key, "authorization") {
		return true
	}
	switch key {
	case "auth", "authorization", "proxyauthorization", "apikey", "xapikey", "xmanagementkey", "managementkey",
		"token", "accesstoken", "authtoken", "refreshtoken", "idtoken", "sessiontoken", "bearertoken",
		"secret", "clientsecret", "password", "cookie", "setcookie", "session", "sessionid", "credential", "credentials",
		"accountid", "deviceid", "userid", "email", "user", "safetyidentifier", "promptcachekey",
		"header", "headers", "request", "requestbody", "requestheaders", "responseheaders", "input", "inputtext",
		"instructions", "system", "prompt", "messages", "tools", "arguments", "metadata",
		"reasoning", "reasoningcontent", "reasoningtext", "reasoningsummary", "reasoningdetails", "encryptedcontent",
		"thinking", "thinkingcontent", "thinkingtext", "thought", "thoughts", "signature", "summary", "analysis", "analysiscontent":
		return true
	}
	return false
}

// Patch only the spans that must be hidden. Re-encoding the entire JSON would
// lose key order, number spelling, spaces, escapes and sometimes duplicate keys.
func (f *responseFilter) hide(v ojson.Result, base int) bool {
	if v.Raw == "null" || v.Raw == `""` || v.Raw == "[]" || v.Raw == "{}" {
		return true
	}
	start := base + v.Index
	end := start + len(v.Raw)
	if start < f.offset || end > len(f.raw) || f.raw[start:end] != v.Raw {
		return false
	}
	f.out.WriteString(f.raw[f.offset:start])
	// Make omissions distinguishable from values actually returned upstream.
	f.out.WriteString(`"[已隐藏]"`)
	f.offset = end
	return true
}

func (f *responseFilter) value(v ojson.Result, base, depth int, field string, private bool) bool {
	if depth > 48 {
		return false
	}
	if v.Type == ojson.String {
		if private {
			return f.hide(v, base)
		}
		f.decoded.WriteString(v.Str)
		f.decoded.WriteByte('\n')
		switch field {
		case "text", "content", "delta", "outputtext":
			f.fragments.WriteString(v.Str)
		}
		return true
	}
	if v.Type != ojson.JSON {
		return true
	}
	if v.IsObject() {
		// Search every type, including escaped or repeated keys. A malformed
		// event may have failed the business parser for precisely that reason.
		v.ForEach(func(k, item ojson.Result) bool {
			if strings.EqualFold(k.Str, "type") && privateResponseType(item.Str) ||
				strings.EqualFold(k.Str, "thought") && item.Bool() ||
				strings.EqualFold(k.Str, "role") && (item.Str == "user" || item.Str == "system" || item.Str == "developer") {
				private = true
			}
			return !private
		})
	}
	ok := true
	v.ForEach(func(k, item ojson.Result) bool {
		name := field
		if k.Type == ojson.String {
			name = responseField(k.Str)
			if strings.Contains(k.Raw, "\\") {
				f.decoded.WriteString(k.Str)
				f.decoded.WriteByte('\n')
			}
		}
		if hiddenResponseField(name) || private && name != "type" && name != "status" && name != "id" && name != "itemid" && name != "responseid" && name != "outputindex" && name != "sequenceindex" {
			ok = f.hide(item, base)
		} else {
			ok = f.value(item, base, depth+1, name, false)
		}
		return ok
	})
	return ok
}
