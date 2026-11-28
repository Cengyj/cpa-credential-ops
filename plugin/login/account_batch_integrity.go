package login

import (
	"bytes"
	"encoding/gob"
	"errors"

	bolt "go.etcd.io/bbolt"
)

const accountBatchBucketsKey = "account_batch_buckets_v1"

// The marker lets subsequent starts verify required protection buckets without
// decoding all terminal history. An older writer can still add a later bucket;
// adopt it only after validating the authority it wrote in the same transaction.
func prepareAccountBatchStore(tx *bolt.Tx) error {
	meta := tx.Bucket([]byte("meta"))
	marker := string(meta.Get([]byte(accountBatchBucketsKey)))
	b := tx.Bucket([]byte(batchBucket))
	latest := "none"
	if b != nil {
		if b.Bucket([]byte(activeBatchBucket)) == nil {
			return errors.New("storage_unavailable")
		}
		latest = batchBucket
		if b.Bucket([]byte(unconfirmedBatchBucket)) != nil {
			latest = unconfirmedBatchBucket
		}
	}
	if marker == latest {
		return nil
	}
	switch marker {
	case "", "none":
	case batchBucket:
		if latest != unconfirmedBatchBucket {
			return errors.New("storage_unavailable")
		}
	default:
		return errors.New("storage_unavailable")
	}
	if err := validateLegacyAccountBatches(tx, b); err != nil {
		return err
	}
	return meta.Put([]byte(accountBatchBucketsKey), []byte(latest))
}

func validateLegacyAccountBatches(tx *bolt.Tx, b *bolt.Bucket) error {
	commands := tx.Bucket([]byte("idempotency"))
	if err := commands.ForEach(func(key, raw []byte) error {
		var link struct{ BatchVersion uint8 }
		if raw == nil || gob.NewDecoder(bytes.NewReader(raw)).Decode(&link) != nil {
			return errors.New("storage_unavailable")
		}
		if link.BatchVersion != 0 && (link.BatchVersion != 1 || b == nil || b.Get(key) == nil) {
			return errors.New("storage_unavailable")
		}
		return nil
	}); err != nil || b == nil {
		return err
	}
	active, held := b.Bucket([]byte(activeBatchBucket)), b.Bucket([]byte(unconfirmedBatchBucket))
	if err := b.ForEach(func(key, raw []byte) error {
		if raw == nil {
			return nil
		}
		var view batchReceipt
		var link struct {
			BatchVersion uint8
			Fingerprint  string
		}
		command := commands.Get(key)
		if gob.NewDecoder(bytes.NewReader(raw)).Decode(&view) != nil || command == nil ||
			gob.NewDecoder(bytes.NewReader(command)).Decode(&link) != nil || link.BatchVersion != 1 || link.Fingerprint == "" {
			return errors.New("storage_unavailable")
		}
		if view.active() != (active.Get(key) != nil) {
			return errors.New("storage_unavailable")
		}
		for _, row := range view.Items {
			if row.Status == "uncertain" && row.CommitRef != "" && (held == nil || !bytes.Equal(held.Get([]byte(row.CommitRef)), key)) {
				return errors.New("storage_unavailable")
			}
		}
		return nil
	}); err != nil {
		return err
	}
	return active.ForEach(func(key, raw []byte) error {
		if !bytes.Equal(raw, []byte{1}) || b.Get(key) == nil {
			return errors.New("storage_unavailable")
		}
		return nil
	})
}
