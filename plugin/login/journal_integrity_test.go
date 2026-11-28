package login

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestJournalPreservesTruncatedDatabase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "credential-login.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	j, err := openJournal(dir)
	if err == nil {
		_ = j.db.Close()
		t.Fatal("truncated account journal was initialized as an empty installation")
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 0 {
		t.Fatal("failed startup changed the truncated database", err)
	}
}

func TestJournalRequiresAuthorityBucketsBeforeOpening(t *testing.T) {
	for _, missing := range []string{"jobs", "idempotency", "meta", "vault", "accounts", "schema", "hmac"} {
		t.Run(missing, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "accounts")
			j, err := openJournal(dir)
			if err != nil {
				t.Fatal(err)
			}
			err = j.db.Update(func(tx *bolt.Tx) error {
				retained, err := tx.CreateBucket([]byte("retained-fixture"))
				if err != nil {
					return err
				}
				if err := retained.Put([]byte("receipt"), []byte("external write may have happened")); err != nil {
					return err
				}
				if missing == "schema" || missing == "hmac" {
					return tx.Bucket([]byte("meta")).Delete([]byte(missing))
				}
				return tx.DeleteBucket([]byte(missing))
			})
			if err != nil {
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
				t.Fatal("incomplete authority was silently recreated")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed startup rewrote the remaining authority", err)
			}
		})
	}
}

func TestJournalDistinguishesUnusedAndPreviouslyCommittedEmptyDatabase(t *testing.T) {
	for _, used := range []bool{false, true} {
		t.Run(map[bool]string{false: "unused", true: "emptied-after-use"}[used], func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "accounts")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "credential-login.db")
			db, err := bolt.Open(path, 0600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if used {
				if err := db.Update(func(tx *bolt.Tx) error {
					_, err := tx.CreateBucket([]byte("previous-authority"))
					return err
				}); err != nil {
					t.Fatal(err)
				}
				if err := db.Update(func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("previous-authority")) }); err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			j, err := openJournal(dir)
			if j != nil {
				defer j.db.Close()
			}
			if used && err == nil {
				t.Fatal("previously used empty database discarded its unknown history")
			}
			if !used && err != nil {
				t.Fatal("unused initialized bbolt file must remain recoverable", err)
			}
		})
	}
}

func journalAuthority(t *testing.T, db *bolt.DB) map[string][]byte {
	t.Helper()
	values := map[string][]byte{}
	if err := db.View(func(tx *bolt.Tx) error {
		var walk func(string, *bolt.Bucket) error
		walk = func(prefix string, bucket *bolt.Bucket) error {
			return bucket.ForEach(func(key, raw []byte) error {
				path := prefix + "/" + string(key)
				if raw == nil {
					return walk(path, bucket.Bucket(key))
				}
				values[path] = bytes.Clone(raw)
				return nil
			})
		}
		return tx.ForEach(func(key []byte, bucket *bolt.Bucket) error { return walk(string(key), bucket) })
	}); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestJournalIntegrityAdoptionPreservesSchema2Authority(t *testing.T) {
	opts := offlineOptions(t)
	s := offlineService(t, opts)
	if _, err := s.ImportAccounts([]Credentials{offlineStart().Credentials}); err != nil {
		t.Fatal(err)
	}
	seedJobCommandReceipt(t, s)
	if err := s.journal.acceptAccountBatch("retained-batch-command", "retained-fingerprint", batchReceipt{
		Kind: "conversion", Status: "reconciliation_required", Total: 1, Completed: 1,
		Items: []conversionOutcome{{Status: "uncertain", CommitRef: "retained-write"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.journal.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("meta")).Delete([]byte(accountBatchBucketsKey))
	}); err != nil {
		t.Fatal(err)
	}
	before := journalAuthority(t, s.journal.db)
	key := bytes.Clone(s.journal.key)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		j, err := openJournal(opts.Dir)
		if err != nil {
			t.Fatal(err)
		}
		after := journalAuthority(t, j.db)
		for path, value := range before {
			if !bytes.Equal(value, after[path]) {
				_ = j.db.Close()
				t.Fatalf("integrity adoption changed existing data at %s", path)
			}
		}
		if len(after) != len(before)+1 || string(after["meta/"+accountBatchBucketsKey]) != unconfirmedBatchBucket || !bytes.Equal(key, j.key) {
			_ = j.db.Close()
			t.Fatal("adoption did not add exactly the expected bucket-presence marker")
		}
		if err := j.db.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("preserved %d existing key/value records across adoption and repeated open; only meta/%s was added", len(before), accountBatchBucketsKey)
}
