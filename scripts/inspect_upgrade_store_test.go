package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func dispatchSnapshot(t *testing.T, command string, badDigest bool) string {
	t.Helper()
	return makeSnapshot(t, "quality.db", func(tx *bolt.Tx) error {
		rules, err := tx.CreateBucket([]byte("rules"))
		if err != nil {
			return err
		}
		if err := rules.Put([]byte("owner"), []byte(`{"id":"owner"}`)); err != nil {
			return err
		}
		runs, err := tx.CreateBucket([]byte("runs"))
		if err != nil {
			return err
		}
		if err := runs.Put([]byte("live"), []byte(`{"id":"live","config":{"scope_batch_id":"live-batch"}}`)); err != nil {
			return err
		}
		if err := runs.Put([]byte("hidden"), []byte(`{"id":"hidden","history_cleared":true,"config":{"scope_batch_id":"old-batch"}}`)); err != nil {
			return err
		}
		commands, err := tx.CreateBucket([]byte("rule_commands_v1"))
		if err != nil {
			return err
		}
		if err := commands.Put([]byte("dispatch"), []byte(command)); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte("dispatch\x00" + command))
		if badDigest {
			sum[0] ^= 1
		}
		m := tx.Bucket([]byte("meta"))
		if err := m.Put([]byte("rule_command_integrity_required_v1"), []byte("1")); err != nil {
			return err
		}
		return m.Put([]byte("rule_command_integrity_v1"), []byte(fmt.Sprintf(`{"version":1,"count":1,"digest":"%x"}`, sum)))
	})
}

func TestUpgradeRecomputesOnlyMissingDispatchLinks(t *testing.T) {
	const head = `{"kind":"run","state":"completed","request_hash":"opaque","idempotency_key":"dispatch","revision":9007199254740993,"rule_id":"owner","future":{"amount":9007199254740997,"array":["keep",null]},`
	const a = head + `"result":{"count":1,"run_id":"hidden","scope_batch_id":"old-batch","skip_details":[{"run_id":"gone","code":"fixture"}],"preflight_details":[{"run_id":"live"}]}}`
	const b = head + `"results_cleared":true,"result":{"count":1,"skip_details":[{"code":"fixture"}],"preflight_details":[{"run_id":"live"}]}}`
	legacyWrite := strings.Replace(b, `"count":1`, `"waiting":0,"out_of_scope":0,"count":1`, 1)
	before := dispatchSnapshot(t, a, false)
	after := dispatchSnapshot(t, b, false)
	got, err := compareStores([]string{before, after})
	if err != nil || !got.Preserved || got.DispatchReceiptsRepaired != 1 {
		t.Fatal(got, err)
	}
	if got, err := compareStores([]string{before, dispatchSnapshot(t, legacyWrite, false)}); err != nil || !got.Preserved || got.DispatchReceiptsRepaired != 1 {
		t.Fatal(got, err)
	}

	partial := strings.Replace(a, "old-batch", "live-batch", 1)
	remaining := strings.Replace(b, `"results_cleared":true,`, "", 1)
	remaining = strings.Replace(remaining, `"count":1,`, `"count":1,"scope_batch_id":"live-batch",`, 1)
	if got, err := compareStores([]string{dispatchSnapshot(t, partial, false), dispatchSnapshot(t, remaining, false)}); err != nil || got.DispatchReceiptsRepaired != 1 {
		t.Fatal(got, err)
	}
	for label, invalid := range map[string]string{
		"lost_future_field":           strings.Replace(b, `"array":["keep",null]`, `"other":["keep",null]`, 1),
		"changed_large_number":        strings.Replace(b, "9007199254740993", "9007199254740992", 1),
		"changed_future_large_number": strings.Replace(b, "9007199254740997", "9007199254740996", 1),
		"altered_count":               strings.Replace(b, `"count":1`, `"count":2`, 1),
		"deleted_live_detail":         strings.Replace(b, `{"run_id":"live"}`, `{}`, 1),
		"left_dead_detail":            strings.Replace(b, `"code":"fixture"`, `"code":"fixture","run_id":"gone"`, 1),
		"stray_hash":                  strings.Replace(b, "opaque", "changed", 1),
		"missing_clear_flag":          strings.Replace(b, `"results_cleared":true,`, "", 1),
		"duplicate_field":             strings.Replace(b, `"count":1`, `"count":0,"count":1`, 1),
		"nonzero_legacy_default":      strings.Replace(legacyWrite, `"waiting":0`, `"waiting":1`, 1),
		"string_legacy_default":       strings.Replace(legacyWrite, `"waiting":0`, `"waiting":"0"`, 1),
		"decimal_legacy_default":      strings.Replace(legacyWrite, `"waiting":0`, `"waiting":0.0`, 1),
		"unrelated_zero":              strings.Replace(legacyWrite, `"waiting":0`, `"new_default":0`, 1),
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := compareStores([]string{before, dispatchSnapshot(t, invalid, false)}); err == nil {
				t.Fatal("unexpected receipt accepted")
			}
		})
	}
	for _, pair := range [][]string{
		{dispatchSnapshot(t, a, true), after}, {before, dispatchSnapshot(t, b, true)},
		{dispatchSnapshot(t, strings.Replace(a, "completed", "accepted", 1), false), after},
		{dispatchSnapshot(t, strings.Replace(a, "old-batch", "live-batch", 1), false), after},
		{dispatchSnapshot(t, strings.Replace(a, `"count":1`, `"out_of_scope":null,"count":1`, 1), false), dispatchSnapshot(t, legacyWrite, false)},
		{after, dispatchSnapshot(t, legacyWrite, false)},
	} {
		if _, err := compareStores(pair); err == nil {
			t.Fatal("insufficient proof accepted")
		}
	}
}

func TestCommandLinkAuditHasSeparateScopeAcrossScheduledOccurrence(t *testing.T) {
	const initial = `{"kind":"run","state":"completed","idempotency_key":"dispatch","rule_id":"owner","result":{"count":1,"scope_batch_id":"old-batch","skip_details":[{"run_id":"gone","code":"same"}]}}`
	const repaired = `{"kind":"run","state":"completed","idempotency_key":"dispatch","rule_id":"owner","results_cleared":true,"result":{"count":1,"out_of_scope":0,"waiting":0,"skip_details":[{"code":"same"}]}}`
	before, after := dispatchSnapshot(t, initial, false), dispatchSnapshot(t, repaired, false)
	db, err := bolt.Open(after, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("runs")).Put([]byte("later"), []byte(`{"id":"later","config":{"scope_batch_id":"old-batch"}}`))
	})
	if closeErr := db.Close(); err != nil || closeErr != nil {
		t.Fatal(err, closeErr)
	}
	if _, err := compareStores([]string{before, after}); err == nil {
		t.Fatal("full deployment check accepted a newly scheduled run")
	}
	scoped, err := verifyCommandLinks([]string{before, after})
	if err != nil || scoped.Scope != "rule_commands_v1_and_command_integrity_only" || !scoped.IntegrityVerified ||
		scoped.CommandsCompared != 1 || scoped.ReceiptsRepaired != 1 || scoped.RunLinksRemoved != 1 || scoped.BatchLinksRemoved != 1 || scoped.LegacyZerosAdded != 2 {
		t.Fatal(scoped, err)
	}
	for _, pair := range [][]string{
		{dispatchSnapshot(t, initial, true), after}, {before, dispatchSnapshot(t, repaired, true)},
		{before, dispatchSnapshot(t, strings.Replace(repaired, "same", "changed", 1), false)},
		{dispatchSnapshot(t, strings.Replace(initial, "old-batch", "live-batch", 1), false), after},
	} {
		if _, err := verifyCommandLinks(pair); err == nil {
			t.Fatal("scoped audit accepted insufficient proof")
		}
	}
}
