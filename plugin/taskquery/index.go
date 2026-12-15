package taskquery

import (
	"bytes"
	"errors"

	bolt "go.etcd.io/bbolt"

	"github.com/MoeForge/moego/json"
)

const IndexBucket = "task_projection_v1"

// The index is replaceable display data. Authoritative buckets and their
// receipts must be validated before rebuilding it in a single transaction.
func ResetIndex(tx *bolt.Tx) error {
	if tx.Bucket([]byte(IndexBucket)) != nil {
		if err := tx.DeleteBucket([]byte(IndexBucket)); err != nil {
			return err
		}
	}
	if _, err := tx.CreateBucket([]byte(IndexBucket)); err != nil {
		return err
	}
	return resetOrder(tx)
}

func PutIndex(tx *bolt.Tx, bucket, key string, value *Summary) error {
	b := tx.Bucket([]byte(IndexBucket))
	// Authority initialization runs before the index rebuild. Old databases
	// do not need a new mandatory receipt bucket to remain readable.
	if b == nil {
		return nil
	}
	indexKey := []byte(bucket + "\x00" + key)
	if value == nil {
		if err := putOrder(tx, indexKey, b.Get(indexKey), nil, nil); err != nil {
			return err
		}
		return b.Delete(indexKey)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := putOrder(tx, indexKey, b.Get(indexKey), raw, value); err != nil {
		return err
	}
	return b.Put(indexKey, raw)
}

// ReadIndex reads one projection when its public ID is also the authority key.
// A stale projection cannot make a deleted source row visible again.
func ReadIndex(tx *bolt.Tx, bucket, key, ref string) (Summary, error) {
	index := tx.Bucket([]byte(IndexBucket))
	if index == nil {
		return Summary{}, errors.New("task index unavailable")
	}
	raw := index.Get([]byte(bucket + "\x00" + key))
	if raw == nil {
		return Summary{}, ErrNotFound
	}
	authority := tx.Bucket([]byte(bucket))
	if authority == nil {
		return Summary{}, errors.New("task authority unavailable")
	}
	if authority.Get([]byte(key)) == nil {
		return Summary{}, ErrNotFound
	}
	var row Summary
	if json.Unmarshal(raw, &row) != nil || row.Ref != ref || row.ID != key {
		return Summary{}, errors.New("invalid task index")
	}
	return row, nil
}

func ScanIndex(tx *bolt.Tx, emit func(Summary) error) error {
	return scanIndex(tx, nil, emit)
}

// ScanSourceIndex visits projected keys with this prefix in one source bucket.
func ScanSourceIndex(tx *bolt.Tx, bucket, keyPrefix string, emit func(Summary) error) error {
	return scanIndex(tx, []byte(bucket+"\x00"+keyPrefix), emit)
}

func scanIndex(tx *bolt.Tx, prefix []byte, emit func(Summary) error) error {
	b := tx.Bucket([]byte(IndexBucket))
	if b == nil {
		return errors.New("task index unavailable")
	}
	cursor := b.Cursor()
	// ScanIndex visits adjacent rows from the same authority bucket. A
	// read transaction can reuse its seek stack without retaining data
	// outside that transaction. A callback in a write transaction may
	// modify the tree, so it always gets a fresh cursor.
	var authority *bolt.Cursor
	var source []byte
	for key, raw := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, raw = cursor.Next() {
		separator := bytes.IndexByte(key, 0)
		if separator <= 0 {
			return errors.New("invalid task index")
		}
		if tx.Writable() || !bytes.Equal(source, key[:separator]) {
			source = key[:separator]
			bucket := tx.Bucket(source)
			if bucket == nil {
				return errors.New("task authority unavailable")
			}
			authority = bucket.Cursor()
		}
		// Retention can remove source rows without writing a replacement.
		// Stale derived entries are ignored and reclaimed on next startup.
		if exactValue(authority, key[separator+1:]) == nil {
			continue
		}
		var row Summary
		if json.Unmarshal(raw, &row) != nil || row.Ref == "" || row.ID == "" {
			return errors.New("invalid task index")
		}
		if err := emit(row); err != nil {
			return err
		}
	}
	return nil
}

func FindIndex(tx *bolt.Tx, ref string) (Summary, error) {
	var result Summary
	err := ScanIndex(tx, func(row Summary) error {
		if row.Ref == ref {
			result = row
		}
		return nil
	})
	if err != nil {
		return Summary{}, err
	}
	if result.Ref == "" {
		return Summary{}, ErrNotFound
	}
	return result, nil
}
