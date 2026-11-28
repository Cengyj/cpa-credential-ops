//go:build ignore

// Compare private cold snapshots without emitting keys, values, or account identities.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

type upgradeReport struct {
	Preserved             bool `json:"preserved"`
	Compared              int  `json:"compared_records"`
	Projection            bool `json:"derived_projection_present"`
	LayoutAdded           bool `json:"batch_layout_marker_added"`
	LifecycleAdded        bool `json:"rule_lifecycle_marker_added"`
	CommandIntegrityAdded bool `json:"rule_command_integrity_added"`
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

func compareBucket(old, next *bolt.Bucket, meta bool, out *upgradeReport) error {
	if old == nil || next == nil || old.Sequence() != next.Sequence() {
		return errors.New("authority bucket differs")
	}
	if err := old.ForEach(func(k, v []byte) error {
		if child := old.Bucket(k); child != nil {
			return compareBucket(child, next.Bucket(k), false, out)
		}
		found, current := next.Cursor().Seek(k)
		if !bytes.Equal(k, found) || next.Bucket(k) != nil || !bytes.Equal(v, current) {
			return errors.New("authority record differs")
		}
		out.Compared++
		return nil
	}); err != nil {
		return err
	}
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

func compareStores(paths []string) (out upgradeReport, err error) {
	var dbs []*bolt.DB
	defer func() {
		for _, db := range dbs {
			err = errors.Join(err, db.Close())
		}
	}()
	for _, path := range paths {
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() == 0 {
			return out, errors.New("private nonempty snapshots required")
		}
		db, openErr := bolt.Open(path, 0600, &bolt.Options{ReadOnly: true, Timeout: time.Second})
		if openErr != nil {
			return out, errors.New("snapshot open failed")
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
			return out, checkErr
		}
	}
	err = dbs[0].View(func(old *bolt.Tx) error {
		return dbs[1].View(func(next *bolt.Tx) error {
			if err := old.ForEach(func(k []byte, b *bolt.Bucket) error {
				if string(k) == "task_projection_v1" {
					return nil
				}
				return compareBucket(b, next.Bucket(k), string(k) == "meta", &out)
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
	})
	out.Preserved = err == nil
	return out, err
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "two private snapshot paths required")
		os.Exit(2)
	}
	out, err := compareStores(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "original authority did not match the allowed upgrade")
		os.Exit(1)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		os.Exit(1)
	}
	fmt.Println(string(raw))
}
