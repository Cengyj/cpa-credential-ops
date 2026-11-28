package taskquery

import (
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

func ScanIndex(tx *bolt.Tx, emit func(Summary) error) error {
	b := tx.Bucket([]byte(IndexBucket))
	if b == nil {
		return errors.New("task index unavailable")
	}
	return b.ForEach(func(key, raw []byte) error {
		var separator int
		for separator < len(key) && key[separator] != 0 {
			separator++
		}
		if separator == 0 || separator == len(key) {
			return errors.New("invalid task index")
		}
		authority := tx.Bucket(key[:separator])
		if authority == nil {
			return errors.New("task authority unavailable")
		}
		// Retention can remove source rows without writing a replacement.
		// Stale derived entries are ignored and reclaimed on next startup.
		if authority.Get(key[separator+1:]) == nil {
			return nil
		}
		var row Summary
		if json.Unmarshal(raw, &row) != nil || row.Ref == "" || row.ID == "" {
			return errors.New("invalid task index")
		}
		return emit(row)
	})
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
