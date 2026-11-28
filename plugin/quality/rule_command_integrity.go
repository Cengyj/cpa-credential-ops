package quality

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

const ruleCommandIntegrityKey = "rule_command_integrity_v1"
const ruleCommandIntegrityRequiredKey = "rule_command_integrity_required_v1"

type ruleCommandIntegrity struct {
	Version int    `json:"version"`
	Count   uint64 `json:"count"`
	Digest  string `json:"digest"`
}

func ruleCommandEntryHash(key, raw []byte) [sha256.Size]byte {
	h := sha256.New()
	_, _ = h.Write(key)
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(raw)
	var sum [sha256.Size]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func xorRuleCommandEntry(digest []byte, key, raw []byte) {
	sum := ruleCommandEntryHash(key, raw)
	for i := range digest {
		digest[i] ^= sum[i]
	}
}

func readRuleCommandIntegrity(tx *bolt.Tx) (ruleCommandIntegrity, []byte, error) {
	var state ruleCommandIntegrity
	meta := tx.Bucket([]byte("meta"))
	if string(meta.Get([]byte(ruleCommandIntegrityRequiredKey))) != "1" {
		return state, nil, fmt.Errorf("incomplete quality store: command integrity requirement is missing")
	}
	if err := json.Unmarshal(meta.Get([]byte(ruleCommandIntegrityKey)), &state); err != nil {
		return state, nil, fmt.Errorf("incomplete quality store: command integrity receipt is missing or invalid")
	}
	digest, err := hex.DecodeString(state.Digest)
	if err != nil || len(digest) != sha256.Size || state.Version != 1 {
		return state, nil, fmt.Errorf("incomplete quality store: invalid command integrity receipt")
	}
	return state, digest, nil
}

// Legacy adoption is local and explicit: it seals the rows that exist now but
// cannot prove whether an older writer had already lost individual receipts.
func prepareRuleCommandIntegrity(tx *bolt.Tx) error {
	meta := tx.Bucket([]byte("meta"))
	required, receipt := meta.Get([]byte(ruleCommandIntegrityRequiredKey)), meta.Get([]byte(ruleCommandIntegrityKey))
	var count uint64
	digest := make([]byte, sha256.Size)
	if b := tx.Bucket([]byte(ruleCommandsBucket)); b != nil {
		if err := b.ForEach(func(key, raw []byte) error {
			if raw == nil {
				return fmt.Errorf("incomplete quality store: invalid command receipt row")
			}
			count++
			xorRuleCommandEntry(digest, key, raw)
			return nil
		}); err != nil {
			return err
		}
	}
	if required != nil || receipt != nil {
		state, stored, err := readRuleCommandIntegrity(tx)
		if err != nil {
			return err
		}
		if state.Count != count || !bytes.Equal(stored, digest) {
			return fmt.Errorf("incomplete quality store: command receipt count or digest mismatch")
		}
		return nil
	}
	state := ruleCommandIntegrity{Version: 1, Count: count, Digest: hex.EncodeToString(digest)}
	if err := put(tx, "meta", ruleCommandIntegrityKey, &state); err != nil {
		return err
	}
	return meta.Put([]byte(ruleCommandIntegrityRequiredKey), []byte("1"))
}

// Receipt mutations and their integrity accumulator share the source write's
// bbolt transaction; task projections remain replaceable derived state.
func updateRuleCommandIntegrity(tx *bolt.Tx, key, previous, next []byte) error {
	state, digest, err := readRuleCommandIntegrity(tx)
	if err != nil {
		return err
	}
	if previous != nil {
		if state.Count == 0 {
			return fmt.Errorf("incomplete quality store: command receipt count underflow")
		}
		state.Count--
		xorRuleCommandEntry(digest, key, previous)
	}
	if next != nil {
		state.Count++
		xorRuleCommandEntry(digest, key, next)
	}
	state.Digest = hex.EncodeToString(digest)
	return put(tx, "meta", ruleCommandIntegrityKey, &state)
}
