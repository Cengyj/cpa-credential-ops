package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

func makeSnapshot(t *testing.T, name string, change func(*bolt.Tx) error) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	db, err := bolt.Open(p, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("meta"))
		if err != nil {
			return err
		}
		if err := b.Put([]byte("schema"), []byte("2")); err != nil {
			return err
		}
		b, err = tx.CreateBucket([]byte("jobs"))
		if err != nil {
			return err
		}
		if err := b.Put([]byte("opaque-command"), []byte("unknown-write-evidence")); err != nil {
			return err
		}
		if change != nil {
			return change(tx)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUpgradeAllowsOnlyDerivedAdditions(t *testing.T) {
	before := makeSnapshot(t, "before.db", nil)
	after := makeSnapshot(t, "after.db", func(tx *bolt.Tx) error {
		if _, err := tx.CreateBucket([]byte("task_projection_v1")); err != nil {
			return err
		}
		return tx.Bucket([]byte("meta")).Put([]byte("account_batch_buckets_v1"), []byte("none"))
	})
	out, err := compareStores([]string{before, after})
	if err != nil || !out.Preserved || !out.Projection || !out.LayoutAdded || out.Compared != 2 {
		t.Fatalf("%+v %v", out, err)
	}
}

func TestUpgradeRejectsAuthorityLossOrChange(t *testing.T) {
	before := makeSnapshot(t, "before.db", nil)
	for name, mutate := range map[string]func(*bolt.Tx) error{
		"lost": func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte("jobs")) },
		"changed": func(tx *bolt.Tx) error {
			return tx.Bucket([]byte("jobs")).Put([]byte("opaque-command"), []byte("changed"))
		},
		"new_command": func(tx *bolt.Tx) error { return tx.Bucket([]byte("jobs")).Put([]byte("unexpected"), []byte("command")) },
		"unknown_marker": func(tx *bolt.Tx) error {
			return tx.Bucket([]byte("meta")).Put([]byte("account_batch_buckets_v1"), []byte("invalid"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			after := makeSnapshot(t, "after.db", mutate)
			if _, err := compareStores([]string{before, after}); err == nil {
				t.Fatal("unexpected authority accepted")
			}
		})
	}
}

func TestUpgradeRejectsEmptySnapshotWithoutMutation(t *testing.T) {
	before := makeSnapshot(t, "before.db", nil)
	after := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(after, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compareStores([]string{before, after}); err == nil {
		t.Fatal("empty snapshot accepted")
	}
	info, err := os.Stat(after)
	if err != nil || info.Size() != 0 {
		t.Fatal("empty snapshot changed")
	}
}

func TestUpgradeAllowsEmptyLifecycleMigrationWithoutAuthorityChanges(t *testing.T) {
	quality := func(tx *bolt.Tx) error { _, err := tx.CreateBucket([]byte("rules")); return err }
	before := makeSnapshot(t, "before.db", quality)
	for _, bad := range []bool{false, true} {
		after := makeSnapshot(t, "after.db", func(tx *bolt.Tx) error {
			if err := quality(tx); err != nil {
				return err
			}
			b, err := tx.CreateBucket([]byte("rule_revocations_v1"))
			if err != nil {
				return err
			}
			if bad {
				if err := b.Put([]byte("unexpected"), []byte{1}); err != nil {
					return err
				}
			}
			for _, key := range []string{"rule_deletion_buckets_v1", "rule_lifecycle_migration_v1"} {
				if err := tx.Bucket([]byte("meta")).Put([]byte(key), []byte("1")); err != nil {
					return err
				}
			}
			return nil
		})
		out, err := compareStores([]string{before, after})
		if bad && err == nil {
			t.Fatal("unexpected authority deletion marker accepted")
		}
		if !bad && (err != nil || !out.LifecycleAdded || !out.Preserved) {
			t.Fatal(out, err)
		}
	}
}

func TestUpgradeChecksCommandIntegrityAgainstUnchangedReceipts(t *testing.T) {
	for _, populated := range []bool{false, true} {
		quality := func(tx *bolt.Tx) error {
			if _, err := tx.CreateBucket([]byte("rules")); err != nil {
				return err
			}
			if populated {
				b, err := tx.CreateBucket([]byte("rule_commands_v1"))
				if err != nil {
					return err
				}
				return b.Put([]byte("fixture-key"), []byte(`{"kind":"create","state":"consumed"}`))
			}
			return nil
		}
		before := makeSnapshot(t, "before.db", quality)
		for _, scenario := range []string{"valid", "wrong_count", "wrong_digest", "missing_required", "missing_digest", "changed_receipt"} {
			t.Run(fmt.Sprintf("populated=%t/%s", populated, scenario), func(t *testing.T) {
				after := makeSnapshot(t, "after.db", func(tx *bolt.Tx) error {
					if err := quality(tx); err != nil {
						return err
					}
					var sum [sha256.Size]byte
					count := uint64(0)
					if populated {
						sum = sha256.Sum256([]byte("fixture-key\x00" + `{"kind":"create","state":"consumed"}`))
						count = 1
					}
					if scenario == "wrong_count" {
						count++
					}
					if scenario == "wrong_digest" {
						sum[0] ^= 1
					}
					if scenario == "changed_receipt" && populated {
						if err := tx.Bucket([]byte("rule_commands_v1")).Put([]byte("fixture-key"), []byte(`{"kind":"create","state":"completed"}`)); err != nil {
							return err
						}
					}
					meta := tx.Bucket([]byte("meta"))
					if scenario != "missing_required" {
						if err := meta.Put([]byte("rule_command_integrity_required_v1"), []byte("1")); err != nil {
							return err
						}
					}
					if scenario != "missing_digest" {
						raw, err := json.Marshal(struct {
							Version int    `json:"version"`
							Count   uint64 `json:"count"`
							Digest  string `json:"digest"`
						}{1, count, hex.EncodeToString(sum[:])})
						if err != nil {
							return err
						}
						return meta.Put([]byte("rule_command_integrity_v1"), raw)
					}
					return nil
				})
				out, err := compareStores([]string{before, after})
				valid := scenario == "valid" || scenario == "changed_receipt" && !populated
				if valid && (err != nil || !out.Preserved || !out.CommandIntegrityAdded) {
					t.Fatal(out, err)
				}
				if !valid && err == nil {
					t.Fatal("invalid integrity adoption accepted")
				}
			})
		}
	}
}
