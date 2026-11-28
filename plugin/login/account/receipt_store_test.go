package account

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	bolt "go.etcd.io/bbolt"
)

func TestReceiptStoreRejectsLostAuthorityWithoutChangingFile(t *testing.T) {
	for _, mode := range []string{"zero-byte", "missing-bucket", "committed-empty-root"} {
		t.Run(mode, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "receipts")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "login-receipts.db")
			call := func(string, any, any) error {
				t.Fatal("opening the receipt store invoked CPA")
				return nil
			}
			if mode == "zero-byte" {
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				manager, err := New(dir, call)
				if err != nil {
					t.Fatal(err)
				}
				if err := manager.db.Update(func(tx *bolt.Tx) error {
					if mode == "missing-bucket" {
						remaining, err := tx.CreateBucket([]byte("extension-fixture"))
						if err != nil {
							return err
						}
						if err := remaining.Put([]byte("keep"), []byte("receipt")); err != nil {
							return err
						}
					}
					return tx.DeleteBucket([]byte("receipts"))
				}); err != nil {
					t.Fatal(err)
				}
				if err := manager.Close(); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			manager, err := New(dir, call)
			if err == nil {
				_ = manager.Close()
				t.Fatal("missing credential write receipts became an empty valid store")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("failed startup changed evidence", err)
			}
		})
	}
}

func TestReceiptStoreAcceptsUnusedBboltAndPreservesExistingReceipts(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "receipts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "login-receipts.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	call := func(string, any, any) error { return nil }
	m, err := New(dir, call)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("receipts")).Put([]byte("original-command"), []byte(`{"state":"unknown"}`))
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m, err = New(dir, call)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	if err := m.db.View(func(tx *bolt.Tx) error {
		if string(tx.Bucket([]byte("receipts")).Get([]byte("original-command"))) != `{"state":"unknown"}` {
			t.Fatal("existing receipt changed")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
