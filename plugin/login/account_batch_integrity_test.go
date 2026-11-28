package login

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestAccountBatchStoreCannotLoseRestartProtection(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		for _, missing := range []string{"batch", "active", "unconfirmed", "command"} {
			name := missing
			if legacy {
				name = "legacy-" + name
			}
			t.Run(name, func(t *testing.T) {
				dir := filepath.Join(t.TempDir(), "accounts")
				j, err := openJournal(dir)
				if err != nil {
					t.Fatal(err)
				}
				const id = "protected-command"
				view := batchReceipt{Kind: "conversion", Status: "reconciliation_required", Total: 1, Completed: 1,
					Items: []conversionOutcome{{Status: "uncertain", CommitRef: "fixture-write"}}}
				if err := j.acceptAccountBatch(id, "fixture-fingerprint", view); err != nil {
					t.Fatal(err)
				}
				if err := j.db.Update(func(tx *bolt.Tx) error {
					if legacy {
						if err := tx.Bucket([]byte("meta")).Delete([]byte("account_batch_buckets_v1")); err != nil {
							return err
						}
					}
					switch missing {
					case "batch":
						return tx.DeleteBucket([]byte(batchBucket))
					case "active":
						return tx.Bucket([]byte(batchBucket)).DeleteBucket([]byte(activeBatchBucket))
					case "unconfirmed":
						return tx.Bucket([]byte(batchBucket)).DeleteBucket([]byte(unconfirmedBatchBucket))
					case "command":
						// This pre-marker inconsistency must be detected during adoption.
						if err := tx.Bucket([]byte("meta")).Delete([]byte("account_batch_buckets_v1")); err != nil {
							return err
						}
						return tx.Bucket([]byte("idempotency")).Delete([]byte(id))
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				path := j.db.Path()
				if err := j.db.Close(); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				reopened, err := openJournal(dir)
				if err == nil {
					_ = reopened.db.Close()
					t.Fatal("missing batch authority was allowed to bypass restart protection")
				}
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("failed integrity adoption changed stored evidence", err)
				}
			})
		}
	}
}
