package login

import (
	"bytes"
	"encoding/gob"
	"errors"
	"time"

	"github.com/MoeForge/moego/ojson"
	bolt "go.etcd.io/bbolt"
)

func (record idempotency) historyJobID() string {
	if record.JobPath != "" {
		return record.JobID
	}
	value := ojson.ParseBytes(record.Response)
	if value.Get("method").Exists() {
		return value.Get("id").String()
	}
	return ""
}

func (record idempotency) retiredJob(id string) idempotency {
	return idempotency{Retired: true, Fingerprint: record.Fingerprint, JobID: id, JobPath: record.JobPath}
}

func retireHistoryReplies(tx *bolt.Tx, id string) error {
	b := tx.Bucket([]byte("idempotency"))
	expired := map[string]idempotency{}
	if err := b.ForEach(func(k, raw []byte) error {
		var record idempotency
		if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&record); err != nil {
			return err
		}
		if !record.Retired && record.historyJobID() == id {
			expired[string(k)] = record.retiredJob(id)
		}
		return nil
	}); err != nil {
		return err
	}
	for key, record := range expired {
		if err := putGob(tx, "idempotency", key, record); err != nil {
			return err
		}
	}
	return nil
}

func canDeleteJob(record storedJob) bool {
	if record.HistoryDeleted || !terminal(record.View.Status) || securityBlocks(record) {
		return false
	}
	switch record.View.Status {
	case "commit_unknown", "saved_not_adopted", "security_uncertain":
		return false
	default:
		return true
	}
}

// The commit receipt remains the source of the target locator and identity
// until the account has adopted it. Read only the account's checkpoint.
func accountBindingPending(tx *bolt.Tx, job Job) (bool, error) {
	if job.Status != "committed" || job.AccountID == "" {
		return false, nil
	}
	var checkpoint struct {
		View           struct{ LastJobID, LastJobStatus string }
		BindingRetryAt time.Time
	}
	b := tx.Bucket([]byte("accounts"))
	if b == nil {
		return false, errors.New("storage_unavailable")
	}
	raw := b.Get([]byte(job.AccountID))
	if raw == nil {
		return false, nil
	}
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&checkpoint); err != nil {
		return false, err
	}
	return checkpoint.View.LastJobID == job.ID && (checkpoint.View.LastJobStatus != job.Status || !checkpoint.BindingRetryAt.IsZero()), nil
}

func (s *Service) DeleteJob(id string, revision uint64) error {
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	if err := s.accountReady(); err != nil {
		return err
	}
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil || j.record.HistoryDeleted {
		s.mu.Unlock()
		return errors.New("not_found")
	}
	allowed := canDeleteJob(j.record) && j.record.View.Revision == revision
	s.mu.Unlock()
	if !allowed {
		return errors.New("conflict")
	}
	// Apply the completed job's account effects before removing its result.
	if err := s.syncAccountJobsLocked(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.fault {
		return errors.New("storage_unavailable")
	}
	j = s.jobs[id]
	if j == nil || j.record.HistoryDeleted {
		return errors.New("not_found")
	}
	v := j.record.View
	if !canDeleteJob(j.record) || v.Revision != revision {
		return errors.New("conflict")
	}
	if a := s.accounts[v.AccountID]; a.View.LastJobID == id && !a.BindingRetryAt.IsZero() {
		return errors.New("conflict")
	}
	if err := s.journal.removeResolvedSecurityJournal(j.record); err != nil {
		return err
	}
	// Keep the account's ordering checkpoint and rate-limit evidence until
	// retention prunes this record. The history content and log events are dropped.
	deleted := storedJob{
		HistoryDeleted:  true,
		PlanObserved:    j.record.PlanObserved,
		AccountSequence: j.record.AccountSequence,
		Created:         j.record.Created,
		Updated:         s.opts.Now(),
		RateKey:         j.record.RateKey,
		View:            Job{ID: id, AccountID: v.AccountID, Status: v.Status},
	}
	if err := s.journal.db.Update(func(tx *bolt.Tx) error {
		if err := retireHistoryReplies(tx, id); err != nil {
			return err
		}
		return putGob(tx, "jobs", id, deleted)
	}); err != nil {
		return errors.New("storage_unavailable")
	}
	s.jobs[id] = &session{record: deleted}
	s.detailQueries.forget(id)
	return nil
}
