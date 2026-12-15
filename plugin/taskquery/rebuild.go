package taskquery

import (
	"bytes"
	"encoding/binary"
	"slices"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

// RebuildIndex runs only inside the domain's startup transaction, after the
// authority and receipt checks. It never writes to the source buckets.
func RebuildIndex(tx *bolt.Tx, sources []string, summarize func(bucket, key string, raw []byte) (*Summary, error)) error {
	if err := ResetIndex(tx); err != nil {
		return err
	}
	primary, order := tx.Bucket([]byte(IndexBucket)), tx.Bucket([]byte(orderBucket))
	// Bulk construction fills the initial pages more densely while retaining
	// room for subsequent updates. Regular write transactions use bbolt defaults.
	primary.FillPercent, order.FillPercent = 0.75, 0.75
	// Appending sorted keys avoids repeated array shifts and counter rewrites
	// in a newly created bbolt bucket. Only metadata is held for the sort.
	type entry struct{ key, meta []byte }
	var entries []entry
	for _, name := range sources {
		bucket := tx.Bucket([]byte(name))
		if bucket == nil {
			continue
		}
		if err := bucket.ForEach(func(k, raw []byte) error {
			row, err := summarize(name, string(k), raw)
			if err != nil || row == nil {
				return err
			}
			value, err := json.Marshal(row)
			if err != nil {
				return err
			}
			source := []byte(name + "\x00" + string(k))
			if err := primary.Put(source, value); err != nil {
				return err
			}
			if order.Sequence() == 0 {
				return nil
			}
			key := sortedKey(row)
			if key == nil {
				entries = nil
				return order.SetSequence(0)
			}
			entries = append(entries, entry{key, orderValue(key, source, value, row)})
			return nil
		}); err != nil {
			return err
		}
	}
	if order.Sequence() == 0 {
		return nil
	}
	slices.SortFunc(entries, func(a, b entry) int { return bytes.Compare(a.key, b.key) })
	for start := 0; start < len(entries); {
		key := entries[start].key
		prefix := key[:2+int(binary.BigEndian.Uint16(key))]
		end := start + 1
		for end < len(entries) && bytes.HasPrefix(entries[end].key, prefix) {
			if bytes.Equal(entries[end].key, entries[end-1].key) {
				return order.SetSequence(0)
			}
			end++
		}
		if err := order.Put(prefix, binary.BigEndian.AppendUint64(nil, uint64(end-start))); err != nil {
			return err
		}
		for _, e := range entries[start:end] {
			if err := order.Put(e.key, e.meta); err != nil {
				return err
			}
		}
		start = end
	}
	return order.SetSequence(uint64(len(entries)) + 1)
}
