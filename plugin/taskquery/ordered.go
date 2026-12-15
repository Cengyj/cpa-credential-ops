package taskquery

import (
	"bytes"
	"container/heap"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"unicode/utf8"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

// OrderedIndex is optional, replaceable display metadata in the same transaction
// as the primary projection. It cannot serve detail requests or authorize work.
type OrderedIndex struct {
	View      func(func(*bolt.Tx) error) error
	Available func() bool
	Resolve   func(*bolt.Tx, *Summary) error
	// Observe reports counts only. No query values or row contents leave the transaction.
	Observe func(visited, decoded int)
}

const (
	orderBucket        = "task_projection_order_v1"
	flagActive    byte = 1
	flagAttention byte = 2
)

var errScan = errors.New("task order index requires a projection scan")
var orderCRC = crc32.MakeTable(crc32.Castagnoli)

func resetOrder(tx *bolt.Tx) error {
	name := []byte(orderBucket)
	if tx.Bucket(name) != nil {
		if err := tx.DeleteBucket(name); err != nil {
			return err
		}
	}
	b, err := tx.CreateBucket(name)
	if err != nil {
		return err
	}
	// Zero marks an unavailable index. Otherwise the sequence is row count + 1.
	return b.SetSequence(1)
}

func objectPrefix(id string) []byte {
	prefix := make([]byte, 2, len(id)+2)
	binary.BigEndian.PutUint16(prefix, uint16(len(id)))
	return append(prefix, id...)
}

// Signed seconds and nanos preserve the full JSON timestamp range, including
// nil (the zero time) and pre-epoch values. Ref breaks ties in ascending order.
func appendOrder(prefix []byte, p position) []byte {
	sec := uint64(p.Created.Unix()) ^ (uint64(1) << 63)
	prefix = binary.BigEndian.AppendUint64(prefix, ^sec)
	prefix = binary.BigEndian.AppendUint32(prefix, ^uint32(p.Created.Nanosecond()))
	return append(prefix, p.Ref...)
}

func sortedKey(v *Summary) []byte {
	if v == nil || v.ID == "" || v.Ref == "" || len(v.Object.ID)+len(v.Ref)+14 > bolt.MaxKeySize || !utf8.ValidString(v.Object.ID) || !utf8.ValidString(v.Ref) {
		return nil
	}
	key := make([]byte, 2, 14+len(v.Object.ID)+len(v.Ref))
	binary.BigEndian.PutUint16(key, uint16(len(v.Object.ID)))
	return appendOrder(append(key, v.Object.ID...), stamp(*v))
}

func flags(v *Summary) byte {
	var f byte
	if v.Active {
		f |= flagActive
	}
	if v.NeedsAttention {
		f |= flagAttention
	}
	return f
}

func orderSum(key, meta, raw []byte) uint32 {
	sum := crc32.Update(0, orderCRC, key)
	sum = crc32.Update(sum, orderCRC, meta)
	return crc32.Update(sum, orderCRC, raw)
}

func changeCount(b *bolt.Bucket, key []byte, add bool) error {
	prefix := key[:2+int(binary.BigEndian.Uint16(key))]
	value := b.Get(prefix)
	var count uint64
	if value != nil {
		if len(value) != 8 {
			return errScan
		}
		count = binary.BigEndian.Uint64(value)
	}
	total := b.Sequence()
	if add {
		count++
		total++
	} else {
		if count == 0 || total < 2 {
			return errScan
		}
		count--
		total--
	}
	if err := b.SetSequence(total); err != nil {
		return err
	}
	if count == 0 {
		return b.Delete(prefix)
	}
	return b.Put(prefix, binary.BigEndian.AppendUint64(nil, count))
}

// An unavailable derived tree must not prevent an authority update. Physical
// bbolt errors still abort the domain transaction, including its primary index.
func putOrder(tx *bolt.Tx, source, prior, raw []byte, v *Summary) error {
	b := tx.Bucket([]byte(orderBucket))
	if b == nil || b.Sequence() == 0 || (prior == nil && v == nil) {
		return nil
	}
	err := replaceOrder(b, source, prior, raw, v)
	if errors.Is(err, errScan) {
		return b.SetSequence(0)
	}
	return err
}

func replaceOrder(b *bolt.Bucket, source, prior, raw []byte, v *Summary) error {
	key := sortedKey(v)
	if v != nil && key == nil {
		return errScan
	}
	var existing []byte
	if key != nil {
		existing = b.Get(key)
	}
	if existing != nil {
		if prior == nil || len(existing) <= 5 || !bytes.Equal(existing[5:], source) || binary.BigEndian.Uint32(existing) != orderSum(key, existing[4:], prior) {
			return errScan
		}
		if bytes.Equal(raw, prior) {
			return nil
		}
	} else {
		if prior != nil {
			var old Summary
			if json.Unmarshal(prior, &old) != nil {
				return errScan
			}
			previous := sortedKey(&old)
			if previous == nil {
				return errScan
			}
			owner := b.Get(previous)
			if len(owner) <= 5 || !bytes.Equal(owner[5:], source) || binary.BigEndian.Uint32(owner) != orderSum(previous, owner[4:], prior) {
				return errScan
			}
			if err := changeCount(b, previous, false); err != nil {
				return err
			}
			if err := b.Delete(previous); err != nil {
				return err
			}
		}
		if v == nil {
			return nil
		}
		if err := changeCount(b, key, true); err != nil {
			return err
		}
	}
	return b.Put(key, orderValue(key, source, raw, v))
}

func orderValue(key, source, raw []byte, v *Summary) []byte {
	meta := make([]byte, 5, len(source)+5)
	meta[4] = flags(v)
	meta = append(meta, source...)
	binary.BigEndian.PutUint32(meta, orderSum(key, meta[4:], raw))
	return meta
}

type orderHit struct {
	order, raw []byte
	flags      byte
}
type orderHits []orderHit

func (h orderHits) Len() int           { return len(h) }
func (h orderHits) Less(i, j int) bool { return bytes.Compare(h[i].order, h[j].order) > 0 }
func (h orderHits) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *orderHits) Push(v any)        { *h = append(*h, v.(orderHit)) }
func (h *orderHits) Pop() any          { old := *h; *h = old[:len(old)-1]; return old[len(old)-1] }

// Reuse each cursor's traversal stack. Seek can return the next greater key.
func exactValue(c *bolt.Cursor, key []byte) []byte {
	found, raw := c.Seek(key)
	if !bytes.Equal(found, key) {
		return nil
	}
	return raw
}

func (s selection) readOrder(p Provider) (latest, Counts, error) {
	index := p.Ordered
	compound := s.text != "" || s.kind != "" || s.source != ""
	if index == nil || index.View == nil || compound && s.object == "" {
		return nil, Counts{}, errScan
	}
	available := func() bool { return index.Available == nil || index.Available() }
	if !available() {
		return nil, Counts{}, errScan
	}
	var counts Counts
	var result latest
	var visited, decoded int
	err := index.View(func(tx *bolt.Tx) error {
		b, projection := tx.Bucket([]byte(orderBucket)), tx.Bucket([]byte(IndexBucket))
		if b == nil || projection == nil || b.Sequence() == 0 {
			return errScan
		}
		var prefix, after []byte
		if s.object != "" {
			prefix = objectPrefix(s.object)
		}
		if s.after != nil {
			after = appendOrder(nil, *s.after)
		}
		cursor := b.Cursor()
		var name []byte
		var authority *bolt.Cursor
		primary := projection.Cursor()
		var left uint64
		var group []byte
		limit := s.limit + 1
		var hits orderHits
		if compound {
			result = make(latest, 0, limit)
		} else {
			hits = make(orderHits, 0, limit)
		}
		for key, meta := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, meta = cursor.Next() {
			if len(key) < 2 {
				return errScan
			}
			start := 2 + int(binary.BigEndian.Uint16(key))
			if len(key) == start {
				if left != 0 || len(meta) != 8 {
					return errScan
				}
				left = binary.BigEndian.Uint64(meta)
				if left == 0 {
					return errScan
				}
				group = key
				continue
			}
			if left == 0 || len(key) <= start+12 || len(meta) <= 5 || !bytes.Equal(key[:start], group) || meta[4] > 3 {
				return errScan
			}
			left--
			visited++
			source := meta[5:]
			at := bytes.IndexByte(source, 0)
			if at <= 0 {
				return errScan
			}
			if !bytes.Equal(name, source[:at]) {
				name = source[:at]
				bucket := tx.Bucket(name)
				if bucket == nil {
					return errScan
				}
				authority = bucket.Cursor()
			}
			raw := exactValue(primary, source)
			if raw == nil || orderSum(key, meta[4:], raw) != binary.BigEndian.Uint32(meta) {
				return errScan
			}
			// Counts include every matching live row, even before the cursor. Never
			// return a stale projection whose original record was removed by retention.
			if exactValue(authority, source[at+1:]) == nil {
				continue
			}
			if compound {
				// This prefix contains exactly one object, already ordered by
				// time and Ref. Inspect every live member for accurate counts.
				decoded++
				var row Summary
				if json.Unmarshal(raw, &row) != nil || row.Domain != p.Name ||
					flags(&row) != meta[4] || !bytes.Equal(sortedKey(&row), key) {
					return errScan
				}
				if index.Resolve != nil {
					if err := index.Resolve(tx, &row); err != nil {
						return err
					}
				}
				if !s.matches(row) {
					continue
				}
				counts.include(row.Active, row.NeedsAttention)
				if len(result) < limit && (after == nil || bytes.Compare(key[start:], after) > 0) {
					result = append(result, row)
				}
				continue
			}
			active, attention := meta[4]&flagActive != 0, meta[4]&flagAttention != 0
			if s.state == "active" && !active || s.state == "finished" && active || s.state == "attention" && !attention {
				continue
			}
			counts.include(active, attention)
			order := key[start:]
			if after != nil && bytes.Compare(order, after) <= 0 {
				continue
			}
			// Keep only transaction-scoped slices here. Decode the final page before
			// leaving View, including one lookahead for accurate cross-domain pagination.
			hit := orderHit{order, raw, meta[4]}
			if len(hits) < limit {
				hits = append(hits, hit)
				heap.Fix(&hits, len(hits)-1)
			} else if bytes.Compare(order, hits[0].order) < 0 {
				hits[0] = hit
				heap.Fix(&hits, 0)
			}
		}
		if left != 0 || (prefix == nil && uint64(visited)+1 != b.Sequence()) || (prefix != nil && group == nil) {
			return errScan
		}
		if !compound {
			result = make(latest, 0, len(hits))
		}
		for _, hit := range hits {
			var row Summary
			decoded++
			if json.Unmarshal(hit.raw, &row) != nil || row.ID == "" || row.Ref == "" || row.Domain != p.Name || !s.matches(row) || flags(&row) != hit.flags ||
				!bytes.Equal(appendOrder(nil, stamp(row)), hit.order) {
				return errScan
			}
			if index.Resolve != nil {
				if err := index.Resolve(tx, &row); err != nil {
					return err
				}
			}
			result = append(result, row)
		}
		if !available() {
			return errScan
		}
		return nil
	})
	if index.Observe != nil {
		index.Observe(visited, decoded)
	}
	return result, counts, err
}
