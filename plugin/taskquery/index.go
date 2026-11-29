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
	_, err := tx.CreateBucket([]byte(IndexBucket))
	return err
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
		return b.Delete(indexKey)
	}
	raw, err := json.Marshal(value)
	if err != nil {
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
	for key, raw := cursor.Seek(prefix); key != nil && bytes.HasPrefix(key, prefix); key, raw = cursor.Next() {
		separator := bytes.IndexByte(key, 0)
		if separator <= 0 {
			return errors.New("invalid task index")
		}
		authority := tx.Bucket(key[:separator])
		if authority == nil {
			return errors.New("task authority unavailable")
		}
		// Retention can remove source rows without writing a replacement.
		// Stale derived entries are ignored and reclaimed on next startup.
		if authority.Get(key[separator+1:]) == nil {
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
