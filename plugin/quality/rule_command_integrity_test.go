package quality

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

func TestConsumedRuleCommandRowLossFailsClosedBeforeReplay(t *testing.T) {
	for _, damage := range []string{"remove_receipt", "alter_receipt", "remove_digest", "remove_requirement"} {
		t.Run(damage, func(t *testing.T) {
			en, _, _ := scopeFixture(t)
			const body = `{"idempotency_key":"integrity-create","models":["a"],"question_id":"logic-boxes","target_scope":"all_enabled","activation":"keep","name":"integrity"}`
			response := ruleAPI(en, "POST", "/rules", body, nil)
			var rule Rule
			if response.StatusCode != 200 || json.Unmarshal(response.Body, &rule) != nil {
				t.Fatal(response.StatusCode, string(response.Body))
			}
			if err := en.DeleteRule(t.Context(), rule.ID, rule.Revision); err != nil {
				t.Fatal(err)
			}
			en.wg.Wait()
			if err := en.store.Close(); err != nil {
				t.Fatal(err)
			}
			db, err := bolt.Open(filepath.Join(en.cfg.DataDir, "quality.db"), 0600, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Update(func(tx *bolt.Tx) error {
				switch damage {
				case "remove_receipt":
					return tx.Bucket([]byte(ruleCommandsBucket)).Delete([]byte("integrity-create"))
				case "alter_receipt":
					return tx.Bucket([]byte(ruleCommandsBucket)).Put([]byte("integrity-create"), []byte(`{"idempotency_key":"integrity-create","kind":"create","state":"consumed","request_hash":"different"}`))
				case "remove_digest":
					return tx.Bucket([]byte("meta")).Delete([]byte(ruleCommandIntegrityKey))
				default:
					return tx.Bucket([]byte("meta")).Delete([]byte(ruleCommandIntegrityRequiredKey))
				}
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := OpenStore(en.cfg.DataDir, 0); err == nil {
				_ = reopened.Close()
				t.Fatal("missing consumed receipt was treated as a new command")
			}
		})
	}
}

func TestRuleCommandIntegrityAdoptsLegacyOnceAndTracksRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir, 0)
	if err != nil {
		t.Fatal(err)
	}
	command := &ruleCommandRecord{ruleCommandReceipt: ruleCommandReceipt{Key: "legacy-create", Kind: "create", State: "completed", RuleID: "legacy-rule"}, RequestHash: "legacy-hash"}
	if err := store.Write(func(tx *bolt.Tx) error {
		if err := putRuleCommand(tx, command); err != nil {
			return err
		}
		if err := tx.Bucket([]byte("meta")).Delete([]byte(ruleCommandIntegrityKey)); err != nil {
			return err
		}
		return tx.Bucket([]byte("meta")).Delete([]byte(ruleCommandIntegrityRequiredKey))
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir, 0)
	if err != nil {
		t.Fatal("supported legacy adoption failed", err)
	}
	defer func() { _ = store.Close() }()
	var before ruleCommandIntegrity
	if err := store.Get("meta", ruleCommandIntegrityKey, &before); err != nil || before.Count != 1 || before.Version != 1 {
		t.Fatal(before, err)
	}
	abort := errors.New("transaction aborted")
	if err := store.Write(func(tx *bolt.Tx) error {
		consumed := consumedRuleCommand(*command)
		if err := putRuleCommand(tx, &consumed); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	var after ruleCommandIntegrity
	if err := store.Get("meta", ruleCommandIntegrityKey, &after); err != nil || after != before {
		t.Fatal("integrity changed without source commit", after, err)
	}
	if err := store.Write(func(tx *bolt.Tx) error {
		consumed := consumedRuleCommand(*command)
		if err := putRuleCommand(tx, &consumed); err != nil {
			return err
		}
		return prepareRuleCommandIntegrity(tx)
	}); err != nil {
		t.Fatal("legitimate consumption broke integrity", err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = OpenStore(dir, 0)
	if err != nil {
		t.Fatal("valid consumed store did not reopen", err)
	}
}

func TestEstablishedRuleLifecycleDoesNotEraseMissingRuleCorruption(t *testing.T) {
	for _, scenario := range []string{"initial_legacy", "established_missing", "established_deleted"} {
		t.Run(scenario, func(t *testing.T) {
			en, _, rule := scopeFixture(t)
			if scenario != "initial_legacy" {
				if err := en.load(); err != nil {
					t.Fatal(err)
				}
			}
			owned := &Run{ID: "surviving-evidence", Source: "scheduled_probe", Status: "completed", Config: Frozen{RuleID: rule.ID}}
			if err := en.store.Put("runs", owned.ID, owned); err != nil {
				t.Fatal(err)
			}
			if scenario == "established_deleted" {
				audit := en.audit("rule_deleted", rule.ID, "", "", "legacy deletion confirmation")
				if err := en.store.Put("audit", audit.ID, audit); err != nil {
					t.Fatal(err)
				}
			}
			if err := en.store.db.Update(func(tx *bolt.Tx) error { return tx.Bucket([]byte("rules")).Delete([]byte(rule.ID)) }); err != nil {
				t.Fatal(err)
			}
			en.rules, en.runs = map[string]*Rule{}, map[string]*Run{}
			err := en.load()
			if scenario == "established_missing" {
				if err == nil || !strings.Contains(err.Error(), "missing rule without a deletion receipt") {
					t.Fatal("missing row was treated as authorized deletion", err)
				}
				if err := en.store.Get("runs", owned.ID, &Run{}); err != nil {
					t.Fatal("startup erased surviving evidence", err)
				}
				return
			}
			if err != nil || en.runs[owned.ID] != nil {
				t.Fatal("authorized legacy cleanup was blocked", err)
			}
		})
	}
}
