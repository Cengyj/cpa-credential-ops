package quality

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/MoeForge/moego/json"
)

// Byte offsets address cuts in one UTF-8 document, never positions in a live map.
// A single rule or orphan list can itself be larger than a transport segment.
const (
	ruleViewVersion = "rules-v1"
	rulePartBytes   = 768 << 10
	ruleViewBytes   = 64 << 20
	ruleCacheBytes  = 64 << 20
	ruleViewRows    = 65536
	ruleViewSlots   = 8
	ruleViewTTL     = 2 * time.Minute
	ruleCaptures    = 2
	ruleReaders     = 6
)

var (
	errRuleViewBusy    = errors.New("unavailable: 规则视图暂不可用，请稍后刷新。")
	errRuleViewExpired = errors.New("snapshot_expired: 规则视图已失效，请从头读取。")
	errRuleViewRequest = errors.New("invalid_request: 规则视图参数不完整。")
)

type ruleViews struct {
	reading   atomic.Int32
	capturing atomic.Int32
	mu        sync.Mutex
	recent    []*ruleSnapshot
}

type ruleViewAccess struct {
	connection                          directoryConnection
	capabilities                        HostCapabilities
	schedule, automaticPause, providers bool
	generation                          uint64
}

type ruleSnapshot struct {
	id                    string
	created               time.Time
	access                ruleViewAccess
	digest                string
	total, orphaned, size int
	// Only multi-part snapshots retain bytes. No requests, keys or engine pointers.
	body    []byte
	offsets []int
}

type ruleDocument struct {
	Items   []*ruleView       `json:"items"`
	Orphans []HandlingSummary `json:"orphaned_handling"`
}

type rulePacket struct {
	View     string `json:"view"`
	Snapshot string `json:"snapshot"`
	Digest   string `json:"digest"`
	Total    int    `json:"total"`
	Orphaned int    `json:"orphaned_count"`
	Size     int    `json:"size"`
	Offset   int    `json:"offset"`
	SameAs   string `json:"same_as,omitempty"`
	Part     string `json:"part,omitempty"`
}

func (s *ruleSnapshot) packet(offset int, part []byte, same string) rulePacket {
	return rulePacket{View: ruleViewVersion, Snapshot: s.id, Digest: s.digest, Total: s.total, Orphaned: s.orphaned,
		Size: s.size, Offset: offset, SameAs: same, Part: string(part)}
}

func validRuleToken(s string) bool {
	if len(s) != 32 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (en *Engine) readRuleView(ctx context.Context, q url.Values) (rulePacket, error) {
	var empty rulePacket
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	for k, v := range q {
		if len(v) != 1 {
			return empty, errRuleViewRequest
		}
		switch k {
		case "view", "limit", "offset":
		case "snapshot", "basis":
			if !validRuleToken(v[0]) {
				return empty, errRuleViewRequest
			}
		default:
			return empty, errRuleViewRequest
		}
	}
	token, basis := q.Get("snapshot"), q.Get("basis")
	offset, err := strconv.Atoi(q.Get("offset"))
	if err != nil || offset < 0 || offset >= ruleViewBytes || strconv.Itoa(offset) != q.Get("offset") ||
		q.Get("limit") != "100" || q.Get("view") != ruleViewVersion || (token == "") != (offset == 0) || token != "" && basis != "" {
		return empty, errRuleViewRequest
	}
	cache := &en.ruleViews
	readers := cache.reading.Add(1)
	defer cache.reading.Add(-1)
	if readers > ruleReaders {
		return empty, errRuleViewBusy
	}
	if token != "" {
		connection := en.directoryConnection()
		s := cache.lookup(token, en.now())
		if s == nil || s.access.connection != connection || s.access.capabilities != en.Capabilities() {
			return empty, errRuleViewExpired
		}
		i, ok := slices.BinarySearch(s.offsets, offset)
		if !ok || i+1 >= len(s.offsets) {
			return empty, errRuleViewRequest
		}
		pkt := s.packet(offset, s.body[offset:s.offsets[i+1]], "")
		if connection != en.directoryConnection() {
			return empty, errRuleViewExpired
		}
		return pkt, ctx.Err()
	}
	captures := cache.capturing.Add(1)
	defer cache.capturing.Add(-1)
	if captures > ruleCaptures {
		return empty, errRuleViewBusy
	}
	// The basis is a transfer hint only. Always rebuild the current projection.
	doc, access, err := en.captureRules(ctx)
	if err != nil {
		return empty, err
	}
	if err = doc.prepare(ctx); err != nil {
		return empty, err
	}
	raw, err := doc.encode(ctx)
	if err != nil {
		return empty, err
	}
	sum := sha256.Sum256(raw)
	if err = ctx.Err(); err != nil {
		return empty, err
	}
	if access.connection != en.directoryConnection() || access.capabilities != en.Capabilities() {
		return empty, errRuleViewExpired
	}
	s := &ruleSnapshot{id: ID(), created: en.now(), access: access, digest: hex.EncodeToString(sum[:]), total: len(doc.Items), orphaned: len(doc.Orphans), size: len(raw)}
	if basis != "" {
		if old := cache.lookup(basis, s.created); old != nil && old.access == access && old.digest == s.digest && old.size == s.size {
			cache.remember(s)
			return s.packet(0, nil, basis), nil
		}
	}
	part := raw
	if len(raw) > rulePartBytes {
		if previous := cache.reusable(s, raw); previous != nil {
			s.body, s.offsets = previous.body, previous.offsets
		} else {
			s.body = raw
			s.offsets = []int{0}
			for end := rulePartBytes; end < len(raw); end += rulePartBytes {
				for !utf8.RuneStart(raw[end]) {
					end--
				}
				s.offsets = append(s.offsets, end)
			}
			s.offsets = append(s.offsets, len(raw))
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		part = raw[:s.offsets[1]]
	}
	cache.remember(s)
	return s.packet(0, part, ""), nil
}

// The same domain checks as the legacy page run under a single engine lock.
// Sorting, wall-clock formatting, JSON encoding and hashing run after unlock.
func (en *Engine) captureRules(ctx context.Context) (*ruleDocument, ruleViewAccess, error) {
	en.mu.Lock()
	defer en.mu.Unlock()
	access := ruleViewAccess{en.directoryConnection(), en.Capabilities(), en.cfg.SchedulingEnabled, en.cfg.AutomaticPause,
		en.cfg.IncludeProviderTargets, en.scheduleGeneration}
	if en.closed || en.fault != nil || len(en.rules) > ruleViewRows || len(en.managed) > ruleViewRows {
		return nil, access, errRuleViewBusy
	}
	if err := ctx.Err(); err != nil {
		return nil, access, err
	}
	doc := &ruleDocument{Items: make([]*ruleView, 0, len(en.rules)), Orphans: []HandlingSummary{}}
	byID := make(map[string]*ruleView, len(en.rules))
	budget := ruleViewBytes
	handling := handlingProjection{pauses: make(map[string]bool)}
	for id, r := range en.rules {
		if err := ctx.Err(); err != nil {
			return nil, access, err
		}
		if r == nil || id != r.ID || strings.TrimSpace(id) == "" {
			return nil, access, errRuleViewBusy
		}
		// Bound the variable-width user text before allocating the encoded document.
		budget -= len(r.Prompt) + len(r.ReviewStandard) + len(r.Name) + len(id)
		for _, values := range [][]string{r.Models, r.AuthorizedGroups, r.LastManualSkips} {
			for _, value := range values {
				budget -= len(value) + 2
			}
		}
		if summary := r.LastScopeDispatch; summary != nil {
			for _, details := range [][]ScopeSkipDetail{summary.Details, summary.OutOfScopeDetails} {
				for i := range details {
					d := &details[i]
					budget -= 32 + len(d.AuthID) + len(d.Email) + len(d.AuthIndex) + len(d.Code) + len(d.Model) + len(d.Reason)
				}
			}
		}
		if budget < 0 {
			return nil, access, errRuleViewBusy
		}
		if len(en.managed) > 0 {
			// Single-object equivalent of localPause for this locked read.
			if r.ActionID != "" && r.AuthID != "" {
				handling.pauses[r.AuthID] = true
			}
			if r.BlockedAuthID != "" && !access.capabilities.QualityPause {
				handling.pauses[r.BlockedAuthID] = true
			}
		}
		v := &ruleView{Rule: en.ruleForDisplayLocked(r)}
		doc.Items = append(doc.Items, v)
		byID[id] = v
	}
	for id, d := range en.managed {
		if err := ctx.Err(); err != nil {
			return nil, access, err
		}
		if d == nil || id != d.AuthID || strings.TrimSpace(id) == "" {
			return nil, access, errRuleViewBusy
		}
		v := byID[d.RuleID]
		if v != nil && !activeDisposition(d) || v == nil && !en.orphanedHandlingLocked(d) {
			continue
		}
		h := summarizeHandling(d, handling.eligibleLocked(en, d))
		h.OwnerRuleID = d.RuleID
		if v != nil {
			v.Handling = append(v.Handling, h)
		} else {
			doc.Orphans = append(doc.Orphans, h)
		}
	}
	return doc, access, nil
}

// This scratch index only exists while captureRules holds en.mu. No value
// reaches a command. A group has a single decision exactly when its owner,
// action ID, group ID and complete ordered member list agree. Never infer
// ownership from a shared name or from a partially matching member list.
type handlingProjection struct {
	pauses map[string]bool
	groups map[handlingGroup]groupCheck
}

type handlingGroup struct{ owner, action, group string }
type groupCheck struct {
	members  []string
	eligible bool
}

func (h *handlingProjection) eligibleLocked(en *Engine, d *CredentialDisposition) bool {
	paused := func(id string) bool {
		return h.pauses[id] || retainedPauseDisposition(en.managed[id])
	}
	r := en.rules[d.RuleID]
	if d.Snapshot.ProviderMechanism != "group_disabled" {
		return en.checkHandlingGroupLocked(d, r, paused)
	}
	key := handlingGroup{d.RuleID, d.ActionID, d.Snapshot.ProviderGroupID}
	members := d.Snapshot.ProviderMembers
	if key.group == "" || !slices.Contains(members, d.AuthID) {
		return false
	}
	if group, ok := h.groups[key]; ok && slices.Equal(group.members, members) {
		return group.eligible
	}
	if h.groups == nil {
		h.groups = make(map[handlingGroup]groupCheck)
	}
	ok := en.checkHandlingGroupLocked(d, r, paused)
	h.groups[key] = groupCheck{members, ok}
	return ok
}

func (doc *ruleDocument) prepare(ctx context.Context) error {
	sort.Slice(doc.Items, func(i, j int) bool { return doc.Items[i].ID < doc.Items[j].ID })
	sortHandling := func(rows []HandlingSummary) {
		if len(rows) > 1 {
			sort.Slice(rows, func(i, j int) bool { return rows[i].AuthID < rows[j].AuthID })
		}
	}
	for _, v := range doc.Items {
		if err := ctx.Err(); err != nil {
			return err
		}
		handling := v.Handling
		sortHandling(handling)
		*v = viewRule(v.Rule)
		v.Handling = handling
	}
	sortHandling(doc.Orphans)
	return ctx.Err()
}

// Marshal bounded groups with the project codec. Keep their slices only
// until the exact final size is known. This avoids growing and recopying a
// multi-megabyte accumulator. Delimiters are included in the byte budget.
type ruleEncoding struct {
	parts [][]byte
	size  int
}

func (e *ruleEncoding) add(part []byte) error {
	if len(part) > ruleViewBytes-e.size {
		return errRuleViewBusy
	}
	e.size += len(part)
	e.parts = append(e.parts, part)
	return nil
}

func appendRuleArray[T any](ctx context.Context, dst *ruleEncoding, rows []T) error {
	for i := 0; i < len(rows); i += 64 {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, err := json.Marshal(rows[i:min(i+64, len(rows))])
		if err != nil || len(chunk) < 2 || chunk[0] != '[' || chunk[len(chunk)-1] != ']' {
			return errRuleViewBusy
		}
		if i > 0 {
			if err := dst.add([]byte{','}); err != nil {
				return err
			}
		}
		if err := dst.add(chunk[1 : len(chunk)-1]); err != nil {
			return err
		}
	}
	return nil
}

func (doc *ruleDocument) encode(ctx context.Context) ([]byte, error) {
	var out ruleEncoding
	if err := out.add([]byte(`{"items":[`)); err != nil {
		return nil, err
	}
	if err := appendRuleArray(ctx, &out, doc.Items); err != nil {
		return nil, err
	}
	if err := out.add([]byte(`],"orphaned_handling":[`)); err != nil {
		return nil, err
	}
	if err := appendRuleArray(ctx, &out, doc.Orphans); err != nil {
		return nil, err
	}
	if err := out.add([]byte(`]}`)); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Join returns a new owned buffer. It is never mutated or pooled.
	return bytes.Join(out.parts, nil), nil
}

func (c *ruleViews) lookup(id string, now time.Time) *ruleSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.recent {
		if s.id == id && now.Before(s.created.Add(ruleViewTTL)) {
			return s
		}
	}
	return nil
}

// Only the read-only bytes and their cut points can be shared. The fresh
// capture has its own token, timestamp and access checks. Compare outside
// the cache lock; existing snapshots are immutable after publication.
func (c *ruleViews) reusable(s *ruleSnapshot, raw []byte) *ruleSnapshot {
	var match *ruleSnapshot
	c.mu.Lock()
	for _, old := range c.recent {
		if len(old.body) == s.size && old.access == s.access && old.digest == s.digest && s.created.Before(old.created.Add(ruleViewTTL)) {
			match = old
			break
		}
	}
	c.mu.Unlock()
	if match != nil && bytes.Equal(match.body, raw) {
		return match
	}
	return nil
}

func (c *ruleViews) remember(s *ruleSnapshot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entries := make([]*ruleSnapshot, 1, ruleViewSlots)
	entries[0] = s
	// Charge the logical length even for shared buffers.
	size := len(s.body)
	for _, prior := range c.recent {
		if len(entries) >= ruleViewSlots {
			break
		}
		if s.access.connection != prior.access.connection || !s.created.Before(prior.created.Add(ruleViewTTL)) || len(prior.body) > ruleCacheBytes-size {
			continue
		}
		entries = append(entries, prior)
		size += len(prior.body)
	}
	c.recent = entries
}
