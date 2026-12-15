// Package taskquery projects existing domain records without owning commands or execution.
package taskquery

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MoeForge/moego/base64"
	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

var ErrNotFound = errors.New("task_not_found")

type Object struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type Progress struct {
	Completed int  `json:"completed"`
	Total     *int `json:"total,omitempty"`
	Succeeded int  `json:"succeeded"`
	Failed    int  `json:"failed"`
	Cancelled int  `json:"cancelled,omitempty"`
	Unknown   int  `json:"unknown"`
}

type Quality struct {
	Correct   int `json:"correct"`
	Incorrect int `json:"incorrect"`
	Unknown   int `json:"unknown"`
}

type Outcome struct {
	Index   int    `json:"index"`
	Status  string `json:"status"`
	Code    string `json:"code,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

type ResultPage struct {
	Items      []Outcome `json:"items"`
	Offset     int       `json:"offset"`
	Limit      int       `json:"limit"`
	Total      int       `json:"total"`
	HasMore    bool      `json:"has_more"`
	NextOffset *int      `json:"next_offset,omitempty"`
}

// Summary is a display allowlist. Raw requests, prompts, answers, logs and
// credential material never enter the task index or this API.
type Summary struct {
	Ref            string      `json:"ref"`
	ID             string      `json:"id"`
	Domain         string      `json:"domain"`
	Kind           string      `json:"kind"`
	Object         Object      `json:"object"`
	Source         string      `json:"source"`
	Status         string      `json:"status"`
	Stage          string      `json:"stage"`
	CreatedAt      *time.Time  `json:"created_at,omitempty"`
	StartedAt      *time.Time  `json:"started_at,omitempty"`
	UpdatedAt      *time.Time  `json:"updated_at,omitempty"`
	CompletedAt    *time.Time  `json:"completed_at,omitempty"`
	ElapsedMS      *int64      `json:"elapsed_ms,omitempty"`
	Progress       Progress    `json:"progress"`
	Quality        *Quality    `json:"quality,omitempty"`
	Disposition    string      `json:"disposition,omitempty"`
	Summary        string      `json:"summary"`
	Active         bool        `json:"active"`
	NeedsAttention bool        `json:"needs_attention"`
	OutcomeUnknown bool        `json:"outcome_unknown"`
	AllowedActions []string    `json:"allowed_actions"`
	BlockedReason  string      `json:"blocked_reason,omitempty"`
	DetailPath     string      `json:"detail_path"`
	Href           string      `json:"href"`
	ParentRef      string      `json:"parent_ref,omitempty"`
	RelatedRefs    []string    `json:"related_refs,omitempty"`
	ResultPage     *ResultPage `json:"result_page,omitempty"`
}

type Provider struct {
	Ordered    *OrderedIndex
	Name       string
	Scan       func(func(Summary) error) error
	Detail     func(string) (Summary, error)
	DetailPage func(string, int, int) (Summary, error)
}

type Counts struct {
	Total     int `json:"total"`
	Active    int `json:"active"`
	Attention int `json:"attention"`
}

func (c *Counts) include(active, attention bool) {
	c.Total++
	if active {
		c.Active++
	}
	if attention {
		c.Attention++
	}
}

type Failure struct {
	Code          string `json:"code"`
	Source        string `json:"source"`
	ReadRetryable bool   `json:"read_retryable"`
}

type Page struct {
	Items      []Summary `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
	HasMore    bool      `json:"has_more"`
	Limit      int       `json:"limit"`
	Counts     Counts    `json:"counts"`
	Partial    bool      `json:"partial"`
	Errors     []Failure `json:"errors,omitempty"`
}

type position struct {
	Created time.Time `json:"created"`
	Ref     string    `json:"ref"`
}

type cursor struct {
	Version int      `json:"version"`
	Filter  string   `json:"filter"`
	After   position `json:"after"`
}

type selection struct {
	limit                                                  int
	domain, kind, source, state, object, text, fingerprint string
	after                                                  *position
}

func parse(query url.Values) (selection, error) {
	s := selection{limit: 30, domain: query.Get("domain"), kind: query.Get("kind"), source: query.Get("source"), state: query.Get("state"), object: query.Get("object"), text: strings.ToLower(strings.TrimSpace(query.Get("q")))}
	for key, values := range query {
		if !slices.Contains([]string{"limit", "cursor", "domain", "kind", "source", "state", "object", "q"}, key) || len(values) != 1 || len(values[0]) > 4096 {
			return s, errors.New("invalid_request")
		}
	}
	if raw := query.Get("limit"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			return s, errors.New("invalid_request")
		}
		s.limit = value
	}
	if !slices.Contains([]string{"", "quality", "accounts"}, s.domain) || !slices.Contains([]string{"", "active", "attention", "finished"}, s.state) || !slices.Contains([]string{"", "manual", "scheduled"}, s.source) || len(s.text) > 256 || len(s.object) > 512 || len(s.kind) > 64 {
		return s, errors.New("invalid_request")
	}
	fingerprint, _ := json.Marshal([]string{s.domain, s.kind, s.source, s.state, s.object, s.text})
	sum := sha256.Sum256(fingerprint)
	s.fingerprint = hex.EncodeToString(sum[:])
	if encoded := query.Get("cursor"); encoded != "" {
		raw, err := base64.RawURLEncoding.DecodeString(encoded)
		var c cursor
		if err != nil || json.Unmarshal(raw, &c) != nil || c.Version != 1 || c.Filter != s.fingerprint || c.After.Ref == "" {
			return s, errors.New("invalid_cursor")
		}
		s.after = &c.After
	}
	return s, nil
}

func stamp(s Summary) position {
	p := position{Ref: s.Ref}
	if s.CreatedAt != nil {
		p.Created = s.CreatedAt.UTC()
	}
	return p
}

// Creation order is immutable, unlike progress or completion time. Newer
// inserts cannot shift a subsequent page or make an old row appear twice.
func before(a, b position) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.After(b.Created)
	}
	return a.Ref < b.Ref
}

func (s selection) matches(v Summary) bool {
	if s.domain != "" && v.Domain != s.domain || s.kind != "" && v.Kind != s.kind || s.source != "" && v.Source != s.source || s.object != "" && v.Object.ID != s.object {
		return false
	}
	if s.state == "active" && !v.Active || s.state == "attention" && !v.NeedsAttention || s.state == "finished" && v.Active {
		return false
	}
	return s.text == "" || strings.Contains(strings.ToLower(strings.Join([]string{v.Ref, v.ID, v.Kind, v.Object.ID, v.Object.Label, v.Summary}, " ")), s.text)
}

type latest []Summary

func (h latest) Len() int           { return len(h) }
func (h latest) Less(i, j int) bool { return before(stamp(h[j]), stamp(h[i])) }
func (h latest) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *latest) Push(v any)        { *h = append(*h, v.(Summary)) }
func (h *latest) Pop() any          { old := *h; v := old[len(old)-1]; *h = old[:len(old)-1]; return v }

func (h *latest) keep(v Summary, limit int) {
	if len(*h) < limit {
		*h = append(*h, v)
		heap.Fix(h, len(*h)-1)
	} else if before(stamp(v), stamp((*h)[0])) {
		(*h)[0] = v
		heap.Fix(h, 0)
	}
}

func (s selection) scan(p Provider) (latest, Counts, error) {
	if p.Scan == nil {
		return nil, Counts{}, errors.New("task source unavailable")
	}
	local := make(latest, 0, s.limit+1)
	counts := Counts{}
	err := p.Scan(func(v Summary) error {
		if !s.matches(v) {
			return nil
		}
		counts.include(v.Active, v.NeedsAttention)
		if s.after != nil && !before(*s.after, stamp(v)) {
			return nil
		}
		local.keep(v, s.limit+1)
		return nil
	})
	return local, counts, err
}

func Query(query url.Values, providers []Provider, now time.Time) (Page, error) {
	s, err := parse(query)
	if err != nil {
		return Page{}, err
	}
	page := Page{Items: []Summary{}, Limit: s.limit}
	kept := make(latest, 0, s.limit+1)
	for _, p := range providers {
		if s.domain != "" && s.domain != p.Name {
			continue
		}
		// Each source contributes atomically. A broken source cannot leak a
		// misleading prefix while the other workspace remains readable.
		local, counts, err := s.readOrder(p)
		if errors.Is(err, errScan) {
			local, counts, err = s.scan(p)
		}
		if err != nil {
			page.Partial = true
			page.Errors = append(page.Errors, Failure{Code: "task_source_unavailable", Source: p.Name, ReadRetryable: true})
			continue
		}
		page.Counts.Total += counts.Total
		page.Counts.Active += counts.Active
		page.Counts.Attention += counts.Attention
		for _, v := range local {
			kept.keep(v, s.limit+1)
		}
	}
	page.HasMore = len(kept) > s.limit
	slices.SortFunc(kept, func(a, b Summary) int {
		if before(stamp(a), stamp(b)) {
			return -1
		}
		if a.Ref == b.Ref {
			return 0
		}
		return 1
	})
	if page.HasMore {
		kept = kept[:s.limit]
	}
	for _, v := range kept {
		page.Items = append(page.Items, Present(v, now))
	}
	if page.HasMore && !page.Partial {
		raw, _ := json.Marshal(cursor{Version: 1, Filter: s.fingerprint, After: stamp(kept[len(kept)-1])})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
	}
	return page, nil
}

func Present(v Summary, now time.Time) Summary {
	if v.CreatedAt != nil {
		end := now
		if v.CompletedAt != nil {
			end = *v.CompletedAt
		} else if !v.Active {
			return v
		}
		if !end.Before(*v.CreatedAt) {
			ms := end.Sub(*v.CreatedAt).Milliseconds()
			v.ElapsedMS = &ms
		}
	}
	return v
}

func Handle(req pluginapi.ManagementRequest, providers []Provider) pluginapi.ManagementResponse {
	response := pluginapi.ManagementResponse{StatusCode: http.StatusOK, Headers: http.Header{"Content-Type": {"application/json; charset=utf-8"}, "Cache-Control": {"no-store"}, "X-Content-Type-Options": {"nosniff"}}}
	var result any
	var err error
	if strings.HasSuffix(req.Path, "/tasks/detail") {
		ref := req.Query.Get("ref")
		offset, limit, parseErr := detailBounds(req.Query)
		if parseErr != nil {
			err = parseErr
		} else {
			err = ErrNotFound
			for _, p := range providers {
				var v Summary
				var e error
				if p.DetailPage != nil {
					v, e = p.DetailPage(ref, offset, limit)
				} else {
					v, e = p.Detail(ref)
				}
				if errors.Is(e, ErrNotFound) {
					continue
				}
				err = e
				if e == nil {
					result = Present(v, time.Now().UTC())
				}
				break
			}
		}
	} else {
		result, err = Query(req.Query, providers, time.Now().UTC())
	}
	if err != nil {
		code := err.Error()
		response.StatusCode = http.StatusBadRequest
		if errors.Is(err, ErrNotFound) {
			response.StatusCode = http.StatusNotFound
		} else if code != "invalid_request" && code != "invalid_cursor" {
			response.StatusCode = http.StatusServiceUnavailable
			code = "task_source_unavailable"
		}
		result = map[string]any{"error": Failure{Code: code, Source: "task_query", ReadRetryable: response.StatusCode == 503}}
	}
	response.Body, _ = json.Marshal(result)
	return response
}

func detailBounds(query url.Values) (int, int, error) {
	offset, limit := 0, 50
	if len(query.Get("ref")) == 0 || len(query.Get("ref")) > 1024 {
		return 0, 0, errors.New("invalid_request")
	}
	for key, values := range query {
		if len(values) != 1 {
			return 0, 0, errors.New("invalid_request")
		}
		switch key {
		case "ref":
		case "result_offset", "result_limit":
			n, err := strconv.Atoi(values[0])
			if err != nil {
				return 0, 0, errors.New("invalid_request")
			}
			if key == "result_offset" {
				if n < 0 || n > 1000000 {
					return 0, 0, errors.New("invalid_request")
				}
				offset = n
			} else {
				if n < 1 || n > 100 {
					return 0, 0, errors.New("invalid_request")
				}
				limit = n
			}
		default:
			return 0, 0, errors.New("invalid_request")
		}
	}
	return offset, limit, nil
}
