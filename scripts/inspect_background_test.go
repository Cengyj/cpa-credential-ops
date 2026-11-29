package main

import (
	"bytes"
	"encoding/gob"
	"os"
	"path/filepath"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

func backgroundFixture(t *testing.T, account bool, edit func(*bolt.Tx) error) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.db")
	db, err := bolt.Open(path, 0600, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Update(func(tx *bolt.Tx) error {
		names := []string{"meta", "runs", "rules", "audit", "usage", "idempotency", "presets"}
		if account {
			names = []string{"meta", "jobs", "accounts", "vault", "idempotency"}
		}
		for _, name := range names {
			if _, err := tx.CreateBucket([]byte(name)); err != nil {
				return err
			}
		}
		meta := tx.Bucket([]byte("meta"))
		if err := meta.Put([]byte("schema"), []byte("2")); err != nil {
			return err
		}
		if account {
			if err := meta.Put([]byte("hmac"), bytes.Repeat([]byte{7}, 32)); err != nil {
				return err
			}
		}
		if edit != nil {
			return edit(tx)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func fixtureGob(t *testing.T, value any) []byte {
	t.Helper()
	var data bytes.Buffer
	if err := gob.NewEncoder(&data).Encode(value); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func TestBackgroundRejectsMissingCoreAuthority(t *testing.T) {
	quality := backgroundFixture(t, false, nil)
	accounts := backgroundFixture(t, true, nil)
	if report, err := inspect(quality, accounts); err != nil || !report.Quiet {
		t.Fatal("valid empty snapshots were not quiet", report, err)
	}
	for _, name := range []string{"idempotency", "vault", "hmac"} {
		t.Run(name, func(t *testing.T) {
			path := backgroundFixture(t, true, func(tx *bolt.Tx) error {
				if name == "hmac" {
					return tx.Bucket([]byte("meta")).Delete([]byte("hmac"))
				}
				return tx.DeleteBucket([]byte(name))
			})
			if _, err := inspect(quality, path); err == nil {
				t.Fatal("missing account authority passed preflight")
			}
		})
	}
	for _, name := range []string{"audit", "usage", "idempotency", "presets"} {
		t.Run("quality-"+name, func(t *testing.T) {
			path := backgroundFixture(t, false, func(tx *bolt.Tx) error { return tx.DeleteBucket([]byte(name)) })
			if _, err := inspect(path, accounts); err == nil {
				t.Fatal("missing quality authority passed preflight")
			}
		})
	}
}

func TestBackgroundPendingCommandPreventsMaintenanceWindow(t *testing.T) {
	quality := backgroundFixture(t, false, nil)
	accounts := backgroundFixture(t, true, func(tx *bolt.Tx) error {
		raw := fixtureGob(t, struct {
			Fingerprint string
			Pending     bool
		}{"fixture-command", true})
		return tx.Bucket([]byte("idempotency")).Put([]byte("opaque"), raw)
	})
	report, err := inspect(quality, accounts)
	if err != nil || report.Quiet || report.Account.PendingCommands != 1 {
		t.Fatal("unconfirmed admission was ignored", report, err)
	}
}

func TestBackgroundWaitsForPostExecutionPolicyDecision(t *testing.T) {
	accounts := backgroundFixture(t, true, nil)
	for _, action := range []string{"policy_check_pending", "disable_pending", "restore_pending", "delete_pending", "observe_only"} {
		t.Run(action, func(t *testing.T) {
			quality := backgroundFixture(t, false, func(tx *bolt.Tx) error {
				return tx.Bucket([]byte("runs")).Put([]byte("run"), []byte(`{"status":"completed","action_status":"`+action+`"}`))
			})
			report, err := inspect(quality, accounts)
			if err != nil || report.Quiet != (action == "observe_only") || report.Quiet != (report.Quality.ActiveRuns == 0) {
				t.Fatal(report, err)
			}
		})
	}
}

func TestBackgroundReportsEarliestAuthorizedTimer(t *testing.T) {
	quality := backgroundFixture(t, false, func(tx *bolt.Tx) error {
		meta := tx.Bucket([]byte("meta"))
		if err := meta.Put([]byte("settings"), []byte(`{"scheduling_enabled":false}`)); err != nil {
			return err
		}
		if err := meta.Put([]byte("explicit_rule_timers"), []byte(`{"later":true,"earlier":true,"unknown":true,"stopped":true}`)); err != nil {
			return err
		}
		for key, raw := range map[string]string{
			"later":         `{"id":"later","enabled":true,"scheduling_enabled":true,"next_run":"2026-11-28T03:05:00Z"}`,
			"earlier":       `{"id":"earlier","enabled":true,"scheduling_enabled":true,"next_run":"2026-11-28T03:01:00Z"}`,
			"unknown":       `{"id":"unknown","enabled":true,"scheduling_enabled":true}`,
			"stopped":       `{"id":"stopped","enabled":false,"scheduling_enabled":true,"next_run":"2026-11-28T02:00:00Z"}`,
			"no_permission": `{"id":"no_permission","enabled":true,"scheduling_enabled":true,"next_run":"2026-11-28T02:00:00Z"}`,
		} {
			if err := tx.Bucket([]byte("rules")).Put([]byte(key), []byte(raw)); err != nil {
				return err
			}
		}
		return nil
	})
	accounts := backgroundFixture(t, true, nil)
	report, err := inspect(quality, accounts)
	if err != nil || report.Quiet || report.Quality.AuthorizedTimers != 3 || report.Quality.TimersWithoutNextRun != 1 ||
		report.Quality.NextScheduledRun == nil || report.Quality.NextScheduledRun.Format(time.RFC3339) != "2026-11-28T03:01:00Z" {
		t.Fatal(report, err)
	}
}

func TestBackgroundMissingBatchProtectionFailsClosed(t *testing.T) {
	quality := backgroundFixture(t, false, nil)
	for _, mode := range []string{"marker", "legacy-command", "unknown-write"} {
		t.Run(mode, func(t *testing.T) {
			accounts := backgroundFixture(t, true, func(tx *bolt.Tx) error {
				if mode == "marker" {
					return tx.Bucket([]byte("meta")).Put([]byte("account_batch_buckets_v1"), []byte("account-batches-v1"))
				}
				raw := fixtureGob(t, struct {
					Fingerprint  string
					BatchVersion uint8
				}{"fixture-command", 1})
				if err := tx.Bucket([]byte("idempotency")).Put([]byte("opaque"), raw); err != nil {
					return err
				}
				if mode == "legacy-command" {
					return nil
				}
				b, err := tx.CreateBucket([]byte("account-batches-v1"))
				if err != nil {
					return err
				}
				if _, err := b.CreateBucket([]byte("active")); err != nil {
					return err
				}
				raw = fixtureGob(t, struct {
					Status string
					Items  []struct{ Status, CommitRef string }
				}{"reconciliation_required", []struct{ Status, CommitRef string }{{"uncertain", "fixture-write"}}})
				return b.Put([]byte("opaque"), raw)
			})
			if _, err := inspect(quality, accounts); err == nil {
				t.Fatal("incomplete batch protection passed preflight")
			}
		})
	}
}

func TestBackgroundPreservesEmptyInput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(path, path); err == nil {
		t.Fatal("empty snapshot accepted")
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) != 0 {
		t.Fatal("preflight modified an input")
	}
}
