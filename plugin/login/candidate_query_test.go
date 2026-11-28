package login

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSlowCandidateReadDoesNotBlockCancellationOrReturnStaleGrant(t *testing.T) {
	h := newFakeHost()
	opts := offlineOptions(t)
	var block atomic.Bool
	entered, release := make(chan struct{}), make(chan struct{})
	var stop, gate sync.Once
	unblock := func() { stop.Do(func() { close(release) }) }
	defer unblock()
	opts.Call = func(method string, in, out any) error {
		if block.Load() && method == "host.auth.list" {
			gate.Do(func() {
				close(entered)
				<-release
			})
		}
		return h.call(method, in, out)
	}
	s := offlineService(t, opts)
	original := commitCandidate(t, s, startCandidate(t, s, offlineStart()))
	snapshot, err := s.opts.Manager.LoginSnapshot(original.TargetAuthID)
	if err != nil {
		t.Fatal(err)
	}
	r := offlineStart()
	r.Intent, r.TargetAuthID, r.ExpectedIdentityVersion = "reauthorize", original.TargetAuthID, snapshot.IdentityVersion
	j := startCandidate(t, s, r)
	block.Store(true)
	query := make(chan error, 1)
	go func() {
		_, err := s.Candidate(j.CandidateID)
		query <- err
	}()
	<-entered
	cancel := make(chan error, 1)
	go func() {
		_, err := s.Cancel(j.ID, false)
		cancel <- err
	}()
	select {
	case err := <-cancel:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		unblock()
		<-query
		<-cancel
		t.Fatal("candidate display SDK read held the task cancellation lock")
	}
	unblock()
	if err := <-query; SafeCode(err) != "conflict" {
		t.Fatal("late candidate read returned a cancelled grant", err)
	}
	if got := waitLogin(t, s, j.ID, "cancelled"); got.CandidateID != "" {
		t.Fatal("cancelled candidate remained available")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.saves != 1 {
		t.Fatal("query or cancellation wrote another credential")
	}
}
