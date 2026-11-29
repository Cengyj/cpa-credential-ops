//go:build ignore

// Compare private cold snapshots without emitting keys, values, or account identities.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"time"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

type upgradeReport struct {
	DispatchReceiptsRepaired int  `json:"dispatch_receipts_repaired,omitempty"`
	Preserved                bool `json:"preserved"`
	Compared                 int  `json:"compared_records"`
	Projection               bool `json:"derived_projection_present"`
	LayoutAdded              bool `json:"batch_layout_marker_added"`
	LifecycleAdded           bool `json:"rule_lifecycle_marker_added"`
	CommandIntegrityAdded    bool `json:"rule_command_integrity_added"`
}

func verifiedCommandIntegrity(tx *bolt.Tx) bool {
	meta := tx.Bucket([]byte("meta"))
	if meta == nil || tx.Bucket([]byte("rules")) == nil || string(meta.Get([]byte("rule_command_integrity_required_v1"))) != "1" {
		return false
	}
	var digest [sha256.Size]byte
	var count uint64
	if commands := tx.Bucket([]byte("rule_commands_v1")); commands != nil {
		if err := commands.ForEach(func(key, raw []byte) error {
			if raw == nil {
				return errors.New("unexpected nested command bucket")
			}
			h := sha256.New()
			_, _ = h.Write(key)
			_, _ = h.Write([]byte{0})
			_, _ = h.Write(raw)
			for i, value := range h.Sum(nil) {
				digest[i] ^= value
			}
			count++
			return nil
		}); err != nil {
			return false
		}
	}
	expected, err := json.Marshal(struct {
		Version int    `json:"version"`
		Count   uint64 `json:"count"`
		Digest  string `json:"digest"`
	}{1, count, hex.EncodeToString(digest[:])})
	return err == nil && bytes.Equal(meta.Get([]byte("rule_command_integrity_v1")), expected)
}

// Decode the whole receipt, including fields that the current plugin does not
// recognize. UseNumber preserves large revisions and duplicate keys are rejected.
func readJSONValue(dec *json.Decoder) (any, error) {
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		object := make(map[string]any)
		for dec.More() {
			field, err := dec.Token()
			key, ok := field.(string)
			if err != nil || !ok {
				return nil, errors.New("invalid JSON field")
			}
			if _, exists := object[key]; exists {
				return nil, errors.New("duplicate JSON field")
			}
			value, err := readJSONValue(dec)
			if err != nil {
				return nil, err
			}
			object[key] = value
		}
		_, err = dec.Token()
		return object, err
	case json.Delim('['):
		items := []any{}
		for dec.More() {
			item, err := readJSONValue(dec)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		_, err = dec.Token()
		return items, err
	default:
		return token, nil
	}
}

func readReceipt(raw []byte) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := readJSONValue(dec)
	if err != nil {
		return nil, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, false
	}
	obj, ok := value.(map[string]any)
	return obj, ok
}

type dispatchCleanupProof struct {
	visibleRuns    map[string]bool
	visibleBatches map[string]bool
	runLinks       int
	batchLinks     int
	legacyZeros    int
}

func (p *dispatchCleanupProof) loadRuns(tx *bolt.Tx) error {
	if p.visibleRuns != nil {
		return nil
	}
	runs := tx.Bucket([]byte("runs"))
	if runs == nil {
		return errors.New("missing run inventory")
	}
	p.visibleRuns, p.visibleBatches = make(map[string]bool), make(map[string]bool)
	return runs.ForEach(func(k, raw []byte) error {
		var run struct {
			ID             string `json:"id"`
			HistoryCleared bool   `json:"history_cleared"`
			Config         struct {
				Batch string `json:"scope_batch_id"`
			} `json:"config"`
		}
		if raw == nil || json.Unmarshal(raw, &run) != nil || run.ID != string(k) {
			return errors.New("invalid run inventory")
		}
		if !run.HistoryCleared {
			p.visibleRuns[run.ID] = true
			if run.Config.Batch != "" {
				p.visibleBatches[run.Config.Batch] = true
			}
		}
		return nil
	})
}

func (p *dispatchCleanupProof) matches(tx *bolt.Tx, key, previous, current []byte) bool {
	before, ok := readReceipt(previous)
	if !ok || before["kind"] != "run" || before["state"] != "completed" || before["idempotency_key"] != string(key) {
		return false
	}
	result, ok := before["result"].(map[string]any)
	owner, _ := before["rule_id"].(string)
	if !ok || owner == "" || tx.Bucket([]byte("rules")).Get([]byte(owner)) == nil || p.loadRuns(tx) != nil {
		return false
	}
	runLinks, batchLinks := 0, 0
	clearLink := func(object map[string]any, field string, visible map[string]bool, removed *int) bool {
		value, found := object[field]
		if !found {
			return true
		}
		id, ok := value.(string)
		if !ok || id == "" {
			return false
		}
		if !visible[id] {
			delete(object, field)
			(*removed)++
		}
		return true
	}
	if !clearLink(result, "run_id", p.visibleRuns, &runLinks) || !clearLink(result, "scope_batch_id", p.visibleBatches, &batchLinks) {
		return false
	}
	for _, field := range []string{"skip_details", "preflight_details", "out_of_scope_details"} {
		raw, present := result[field]
		if !present {
			continue
		}
		items, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, item := range items {
			obj, ok := item.(map[string]any)
			if !ok || !clearLink(obj, "run_id", p.visibleRuns, &runLinks) {
				return false
			}
		}
	}
	if runLinks+batchLinks == 0 {
		return false
	}
	if _, ok := result["run_id"]; !ok && result["scope_batch_id"] == nil {
		before["results_cleared"] = true
	} else {
		delete(before, "results_cleared")
	}
	after, ok := readReceipt(current)
	if !ok {
		return false
	}
	// The typed writer materializes these two required int fields in receipts
	// created before the fields existed. Accept only an added literal 0.
	newResult, ok := after["result"].(map[string]any)
	if !ok {
		return false
	}
	legacyZeros := 0
	for _, field := range []string{"waiting", "out_of_scope"} {
		if _, existed := result[field]; !existed && newResult[field] == json.Number("0") {
			result[field] = json.Number("0")
			legacyZeros++
		}
	}
	if !reflect.DeepEqual(before, after) {
		return false
	}
	p.runLinks += runLinks
	p.batchLinks += batchLinks
	p.legacyZeros += legacyZeros
	return true
}

func compareBucket(old, next *bolt.Bucket, name string, repair *dispatchCleanupProof, out *upgradeReport) error {
	if old == nil || next == nil || old.Sequence() != next.Sequence() {
		return errors.New("authority bucket differs")
	}
	if err := old.ForEach(func(k, v []byte) error {
		if child := old.Bucket(k); child != nil {
			return compareBucket(child, next.Bucket(k), "", nil, out)
		}
		found, current := next.Cursor().Seek(k)
		if !bytes.Equal(k, found) || next.Bucket(k) != nil {
			return errors.New("authority record differs")
		}
		if !bytes.Equal(v, current) {
			switch {
			case repair != nil && name == "rule_commands_v1" && repair.matches(old.Tx(), k, v, current):
				out.DispatchReceiptsRepaired++
			case repair != nil && name == "meta" && string(k) == "rule_command_integrity_v1":
				// Both complete receipt sets and integrity accumulators were
				// independently verified. Each changed row is checked above.
			default:
				return errors.New("authority record differs")
			}
		}
		out.Compared++
		return nil
	}); err != nil {
		return err
	}
	meta := name == "meta"
	return next.ForEach(func(k, v []byte) error {
		found, _ := old.Cursor().Seek(k)
		if bytes.Equal(k, found) {
			return nil
		}
		if meta && string(k) == "account_batch_buckets_v1" && next.Bucket(k) == nil {
			if string(v) == "none" || string(v) == "account-batches-v1" || string(v) == "unconfirmed-conversions" {
				out.LayoutAdded = true
				return nil
			}
		}
		if meta && (string(k) == "rule_deletion_buckets_v1" || string(k) == "rule_lifecycle_migration_v1") && next.Bucket(k) == nil && string(v) == "1" {
			if next.Tx().Bucket([]byte("rules")) != nil && next.Tx().Bucket([]byte("rule_revocations_v1")) != nil {
				out.LifecycleAdded = true
				return nil
			}
		}
		if meta && (string(k) == "rule_command_integrity_v1" || string(k) == "rule_command_integrity_required_v1") && next.Bucket(k) == nil && verifiedCommandIntegrity(next.Tx()) {
			out.CommandIntegrityAdded = true
			return nil
		}
		return errors.New("unexpected authority record added")
	})
}

func withSnapshots(paths []string, compare func(*bolt.Tx, *bolt.Tx) error) (err error) {
	if len(paths) != 2 {
		return errors.New("two private snapshots required")
	}
	var dbs []*bolt.DB
	defer func() {
		for _, db := range dbs {
			err = errors.Join(err, db.Close())
		}
	}()
	for _, path := range paths {
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() == 0 {
			return errors.New("private nonempty snapshots required")
		}
		db, openErr := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
		if openErr != nil {
			return errors.New("snapshot open failed")
		}
		dbs = append(dbs, db)
		if checkErr := db.View(func(tx *bolt.Tx) error {
			invalid := false
			for range tx.Check() {
				invalid = true
			}
			if invalid {
				return errors.New("snapshot invalid")
			}
			return nil
		}); checkErr != nil {
			return checkErr
		}
	}
	return dbs[0].View(func(old *bolt.Tx) error {
		return dbs[1].View(func(next *bolt.Tx) error { return compare(old, next) })
	})
}

func compareStores(paths []string) (out upgradeReport, err error) {
	err = withSnapshots(paths, func(old, next *bolt.Tx) error {
		var repair *dispatchCleanupProof
		meta := old.Bucket([]byte("meta"))
		if meta != nil && (meta.Get([]byte("rule_command_integrity_required_v1")) != nil ||
			meta.Get([]byte("rule_command_integrity_v1")) != nil) {
			if !verifiedCommandIntegrity(old) || !verifiedCommandIntegrity(next) {
				return errors.New("command integrity proof does not match snapshots")
			}
			repair = &dispatchCleanupProof{}
		}
		if err := old.ForEach(func(k []byte, b *bolt.Bucket) error {
			if string(k) == "task_projection_v1" {
				return nil
			}
			return compareBucket(b, next.Bucket(k), string(k), repair, &out)
		}); err != nil {
			return err
		}
		return next.ForEach(func(k []byte, b *bolt.Bucket) error {
			if string(k) == "task_projection_v1" {
				out.Projection = true
				return nil
			}
			if old.Bucket(k) == nil {
				// A healthy store with no deleted-rule leftovers gains only
				// the empty revocation protocol and its two version markers.
				if string(k) == "rule_revocations_v1" && b.Stats().KeyN == 0 && b.Sequence() == 0 {
					meta := next.Bucket([]byte("meta"))
					if meta != nil && string(meta.Get([]byte("rule_deletion_buckets_v1"))) == "1" && string(meta.Get([]byte("rule_lifecycle_migration_v1"))) == "1" {
						return nil
					}
				}
				return errors.New("unexpected authority bucket added")
			}
			return nil
		})
	})
	out.Preserved = err == nil
	return out, err
}

type commandLinkReport struct {
	Scope             string `json:"scope"`
	CommandsCompared  int    `json:"commands_compared"`
	ReceiptsRepaired  int    `json:"dispatch_receipts_repaired"`
	RunLinksRemoved   int    `json:"run_links_removed"`
	BatchLinksRemoved int    `json:"batch_links_removed"`
	LegacyZerosAdded  int    `json:"legacy_zero_fields_added"`
	IntegrityVerified bool   `json:"both_command_integrity_digests_verified"`
}

// This separate audit can compare cold snapshots on opposite sides of a
// scheduled occurrence. Its report makes no assertion about other buckets.
func verifyCommandLinks(paths []string) (out commandLinkReport, err error) {
	err = withSnapshots(paths, func(old, next *bolt.Tx) error {
		if !verifiedCommandIntegrity(old) || !verifiedCommandIntegrity(next) {
			return errors.New("command integrity proof does not match snapshots")
		}
		name := "rule_commands_v1"
		var compared upgradeReport
		var proof dispatchCleanupProof
		if err := compareBucket(old.Bucket([]byte(name)), next.Bucket([]byte(name)), name, &proof, &compared); err != nil {
			return err
		}
		out = commandLinkReport{
			Scope: "rule_commands_v1_and_command_integrity_only", CommandsCompared: compared.Compared,
			ReceiptsRepaired: compared.DispatchReceiptsRepaired, RunLinksRemoved: proof.runLinks,
			BatchLinksRemoved: proof.batchLinks, LegacyZerosAdded: proof.legacyZeros, IntegrityVerified: true,
		}
		return nil
	})
	return out, err
}

func main() {
	args := os.Args[1:]
	commandLinks := len(args) > 0 && args[0] == "--verify-command-links"
	if commandLinks {
		args = args[1:]
	}
	if len(args) != 2 {
		fmt.Fprintln(os.Stderr, "two private snapshot paths required")
		os.Exit(2)
	}
	var out any
	var err error
	if commandLinks {
		out, err = verifyCommandLinks(args)
	} else {
		out, err = compareStores(args)
	}
	if err != nil {
		if commandLinks {
			fmt.Fprintln(os.Stderr, "private command-link and integrity verification failed")
		} else {
			fmt.Fprintln(os.Stderr, "original authority did not match the allowed upgrade")
		}
		os.Exit(1)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		os.Exit(1)
	}
	fmt.Println(string(raw))
}
