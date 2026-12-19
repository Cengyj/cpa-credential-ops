package quality

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"iter"
	"net/url"
	"strings"

	bolt "go.etcd.io/bbolt"
)

const (
	responseBucket   = "response_bodies_v1"
	responseOrder    = "order"
	responseOverhead = 1024 // Charge for keys, the FIFO index and small records.
)

type responseDetail struct {
	RunID   string           `json:"run_id"`
	Capture *ResponseCapture `json:"capture"`
	Body    string           `json:"body"`
}

func runResponseCaptures(r *Run) iter.Seq[*ResponseCapture] {
	return func(yield func(*ResponseCapture) bool) {
		for _, samples := range [][]Sample{r.Samples, r.Controls} {
			for i := range samples {
				c := samples[i].ResponseCapture
				if c == nil || c.ID == "" {
					continue
				}
				if !yield(c) {
					return
				}
			}
		}
	}
}

func responseKey(runID, ref string) []byte {
	return []byte(runID + "\x00" + ref)
}

// Body rows are keyed by run and capture, each prefixed by its FIFO number.
// The outer bucket sequence tracks the charged bytes. The nested order bucket
// supplies monotonic sequence numbers and allows eviction without a full scan.
func saveResponse(tx *bolt.Tx, p *pendingResponse, maxStorage int64) error {
	if p == nil || p.capture == nil || p.body == "" {
		return nil
	}
	charge := int64(len(p.body)) + responseOverhead
	budget := min(maxStorage/8, 32<<20)
	b := tx.Bucket([]byte(responseBucket))
	page := int64(tx.DB().Info().PageSize)
	used := tx.Size() - int64(tx.DB().Stats().FreePageN)*page
	// Keep room for the run, normal indexes and copy-on-write pages. Reclaimed
	// pages may not become available until a later transaction.
	headroom := maxStorage - used - max(maxStorage/16, 16*page)
	if charge > budget || charge > headroom {
		p.capture.ID, p.capture.StoredBytes, p.capture.Unavailable = "", 0, "capacity"
		if b != nil {
			reclaim := max(0, min(charge, budget)-headroom)
			return trimResponseBytes(b, max(0, min(budget, int64(b.Sequence())-reclaim)))
		}
		return nil
	}
	var err error
	if b == nil {
		if b, err = tx.CreateBucket([]byte(responseBucket)); err != nil {
			return err
		}
	}
	key := responseKey(p.runID, p.capture.ID)
	if b.Get(key) != nil {
		return fmt.Errorf("duplicate response identity")
	}
	order, err := b.CreateBucketIfNotExists([]byte(responseOrder))
	if err != nil {
		return err
	}
	if err := trimResponseBytes(b, budget-charge); err != nil {
		return err
	}
	seq, err := order.NextSequence()
	if err != nil {
		return err
	}
	raw := make([]byte, 8+len(p.body))
	binary.BigEndian.PutUint64(raw, seq)
	copy(raw[8:], p.body)
	if err := order.Put(raw[:8], key); err != nil {
		return err
	}
	if err := b.Put(key, raw); err != nil {
		return err
	}
	p.capture.StoredBytes = len(p.body)
	return b.SetSequence(b.Sequence() + uint64(charge))
}

func trimResponseBytes(b *bolt.Bucket, limit int64) error {
	order := b.Bucket([]byte(responseOrder))
	for b.Sequence() > uint64(limit) {
		if order == nil {
			return fmt.Errorf("missing response order")
		}
		_, key := order.Cursor().First()
		if err := deleteResponse(b, key); err != nil {
			return err
		}
	}
	return nil
}

func deleteResponse(b *bolt.Bucket, key []byte) error {
	raw := b.Get(key)
	order := b.Bucket([]byte(responseOrder))
	if len(raw) <= 8 || order == nil || !bytes.Equal(order.Get(raw[:8]), key) {
		return fmt.Errorf("invalid response index")
	}
	charge := uint64(len(raw) - 8 + responseOverhead)
	if charge > b.Sequence() {
		return fmt.Errorf("invalid response byte count")
	}
	seq := [8]byte(raw)
	if err := b.Delete(key); err != nil {
		return err
	}
	if err := order.Delete(seq[:]); err != nil {
		return err
	}
	return b.SetSequence(b.Sequence() - charge)
}

// Remove only this run's rows. A partial history window can retain controls
// that have no matching subject, so use the exact surviving capture IDs.
func pruneRunResponses(tx *bolt.Tx, runID string, keep *Run) error {
	b := tx.Bucket([]byte(responseBucket))
	if b == nil {
		return nil
	}
	prefix := responseKey(runID, "")
	cursor := b.Cursor()
	key, _ := cursor.Seek(prefix)
	if !bytes.HasPrefix(key, prefix) {
		return nil
	}
	retained := make(map[string]bool)
	if keep != nil {
		for capture := range runResponseCaptures(keep) {
			retained[capture.ID] = true
		}
	}
	var remove [][]byte
	for ; bytes.HasPrefix(key, prefix); key, _ = cursor.Next() {
		if !retained[string(key[len(prefix):])] {
			remove = append(remove, bytes.Clone(key))
		}
	}
	for _, key := range remove {
		if err := deleteResponse(b, key); err != nil {
			return err
		}
	}
	return nil
}

func (en *Engine) responseDetail(query url.Values) (*responseDetail, error) {
	id, ref := query.Get("id"), query.Get("ref")
	if len(query) != 2 || len(query["id"]) != 1 || len(query["ref"]) != 1 ||
		id == "" || len(id) > 256 || strings.TrimSpace(id) != id || strings.ContainsRune(id, 0) || !validRuleToken(ref) {
		return nil, fmt.Errorf("invalid_request: expected a run id and response ref")
	}
	en.mu.Lock()
	defer en.mu.Unlock()
	r := en.runs[id]
	if r == nil || r.HistoryCleared || en.ruleRevokedLocked(r.Config.RuleID) || ruleDeleting(en.rules[r.Config.RuleID]) {
		return nil, fmt.Errorf("not_found: response")
	}
	for capture := range runResponseCaptures(r) {
		if capture.ID != ref {
			continue
		}
		var body string
		err := en.store.db.View(func(tx *bolt.Tx) error {
			if b := tx.Bucket([]byte(responseBucket)); b != nil {
				raw := b.Get(responseKey(id, ref))
				if len(raw) > 8 && len(raw)-8 == capture.StoredBytes {
					body = string(raw[8:])
				}
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("unavailable: read response: %w", err)
		}
		if body != "" {
			return &responseDetail{RunID: id, Capture: cloneValue(capture), Body: body}, nil
		}
		break
	}
	return nil, fmt.Errorf("not_found: response")
}
