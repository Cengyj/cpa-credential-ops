package quality

import (
	"bytes"
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

func addStoredResponse(t *testing.T, en *Engine, r *Run, model, body string, control bool) *ResponseCapture {
	t.Helper()
	capture := &ResponseCapture{ID: ID(), Source: "offline", Format: "sse", HTTPStatus: 200, ReceivedBytes: len(body), StoredBytes: len(body)}
	sample := Sample{Model: model, ExecutionStatus: "failed", QualityVerdict: "unknown", ResponseCapture: capture}
	next := *r
	if control {
		next.Controls = append(next.Controls, sample)
	} else {
		next.Samples = append(next.Samples, sample)
	}
	c := changes()
	c.runs[r.ID] = &next
	c.response = &pendingResponse{runID: r.ID, capture: capture, body: body}
	if err := en.commitLocked(c); err != nil {
		t.Fatal(err)
	}
	*r = *en.runs[r.ID]
	return capture
}

func checkStoredResponses(t *testing.T, en *Engine, captures ...*ResponseCapture) {
	t.Helper()
	if err := en.store.db.View(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(responseBucket))
		if b == nil {
			t.Fatal("expected a response bucket")
		}
		order := b.Bucket([]byte(responseOrder))
		want := make(map[string]bool)
		var charge uint64
		for _, c := range captures {
			want[c.ID] = true
			charge += uint64(c.StoredBytes + responseOverhead)
		}
		if count := order.Stats().KeyN; count != len(want) || b.Sequence() != charge {
			t.Fatalf("response index has %d rows and %d bytes, want %d and %d", count, b.Sequence(), len(want), charge)
		}
		if err := b.ForEach(func(key, raw []byte) error {
			if raw == nil {
				return nil
			}
			ref := string(key[bytes.IndexByte(key, 0)+1:])
			if !want[ref] || len(raw) <= 8 || !bytes.Equal(order.Get(raw[:8]), key) {
				t.Fatalf("unexpected or unindexed response %s", ref)
			}
			delete(want, ref)
			return nil
		}); err != nil {
			return err
		}
		if len(want) != 0 {
			t.Fatalf("missing response rows %v", want)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResponseStoreDetailAfterRestart(t *testing.T) {
	en, _ := lifeFixture(t)
	if err := en.store.Write(func(tx *bolt.Tx) error {
		if err := saveResponse(tx, &pendingResponse{capture: &ResponseCapture{Unavailable: "empty"}}, en.cfg.MaxStorageBytes); err != nil {
			return err
		}
		if tx.Bucket([]byte(responseBucket)) != nil {
			t.Fatal("empty responses should not create a bucket")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	now := en.now()
	run := &Run{ID: ID(), Status: "failed", Source: "manual_test", CreatedAt: now, CompletedAt: &now}
	const body = "data: {\"partial\":\"response-only-marker\"}\r\n\r\ndata: {"
	subject := addStoredResponse(t, en, run, "a", body, false)
	control := addStoredResponse(t, en, run, "a", "control", true)
	if err := en.store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(en.cfg.DataDir, en.cfg.MaxStorageBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	en.store = reopened
	en.runs, en.rules = map[string]*Run{}, map[string]*Rule{}
	if err = en.load(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/runs", "/runs/detail", "/tasks"} {
		q := url.Values{}
		if path == "/runs/detail" {
			q.Set("id", run.ID)
		}
		res := ruleAPI(en, "GET", path, "", q)
		if res.StatusCode != 200 || bytes.Contains(res.Body, []byte("response-only-marker")) {
			t.Fatalf("body leaked or endpoint failed: %s, %d", path, res.StatusCode)
		}
	}
	for c, want := range map[*ResponseCapture]string{subject: body, control: "control"} {
		q := url.Values{"id": {run.ID}, "ref": {c.ID}}
		res := ruleAPI(en, "GET", "/runs/response", "", q)
		var got responseDetail
		if res.StatusCode != 200 || res.Headers.Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body, &got) != nil ||
			got.RunID != run.ID || got.Capture == nil || *got.Capture != *c || got.Body != want {
			t.Fatalf("incorrect response after restart, status %d", res.StatusCode)
		}
	}
	other := &Run{ID: ID(), Source: "manual_test", Status: "completed", CreatedAt: now, CompletedAt: &now}
	addStoredResponse(t, en, other, "a", "another run", false)
	for _, q := range []url.Values{
		{}, {"id": {run.ID}}, {"id": {run.ID}, "ref": {""}},
		{"id": {run.ID, run.ID}, "ref": {subject.ID}}, {"id": {run.ID}, "ref": {subject.ID, control.ID}},
		{"id": {run.ID}, "ref": {subject.ID}, "extra": {"1"}}, {"id": {" "}, "ref": {control.ID}},
		{"id": {run.ID + "\x00"}, "ref": {subject.ID}}, {"id": {run.ID}, "ref": {strings.Repeat("G", 32)}},
	} {
		if res := ruleAPI(en, "GET", "/runs/response", "", q); res.StatusCode != 400 {
			t.Fatalf("invalid query was accepted: %v (%d)", q, res.StatusCode)
		}
	}
	for _, id := range []string{other.ID, ID()} {
		q := url.Values{"id": {id}, "ref": {subject.ID}}
		if res := ruleAPI(en, "GET", "/runs/response", "", q); res.StatusCode != 404 {
			t.Fatalf("response ref crossed runs, status %d", res.StatusCode)
		}
	}
	// A stale row must not authorize itself, even if it still exists on disk.
	en.runs[run.ID].Samples = nil
	if res := ruleAPI(en, "GET", "/runs/response", "", url.Values{"id": {run.ID}, "ref": {subject.ID}}); res.StatusCode != 404 {
		t.Fatal("unlinked sample could read an orphaned body")
	}
}

func TestResponseStoreFollowsRunRetention(t *testing.T) {
	en, _, rule := semanticsEngine(t)
	en.rules[rule.ID].MaxResults = 1
	now := en.now()
	r := &Run{ID: "round", Source: "scheduled_probe", Status: "failed", CompletedAt: &now, CreatedAt: now,
		Config: Frozen{RuleID: rule.ID, RunConfig: lifeConfig()}}
	addStoredResponse(t, en, r, "a", "control A", true)
	ctrl := addStoredResponse(t, en, r, "b", "control B", true)
	unreached := addStoredResponse(t, en, r, "c", "control C", true)
	addStoredResponse(t, en, r, "a", "subject A", false)
	subject := addStoredResponse(t, en, r, "b", "subject B", false)
	manual := &Run{ID: "round-manual", Source: "manual_test", Status: "failed", CreatedAt: now, CompletedAt: &now}
	extra := addStoredResponse(t, en, manual, "a", "independent", false)
	if err := en.pruneResultCountsLocked(rule.ID); err != nil {
		t.Fatal(err)
	}
	checkStoredResponses(t, en, ctrl, unreached, subject, extra)
	q := url.Values{"id": {r.ID}, "ref": {subject.ID}}
	if detail, err := en.responseDetail(q); err != nil || detail.Body != "subject B" {
		t.Fatal("retained subject was lost", err)
	}
	en.runs[r.ID].HistoryCleared = true
	if detail, err := en.responseDetail(q); err == nil || detail != nil {
		t.Fatal("read after history was archived")
	}
	en.runs[r.ID].HistoryCleared = false
	en.rules[rule.ID].DeletionCommandID = "pending"
	if detail, err := en.responseDetail(q); err == nil || detail != nil {
		t.Fatal("read after rule deletion started")
	}
	en.rules[rule.ID].DeletionCommandID = ""
	en.ruleRevocations = map[string]bool{fingerprint(rule.ID): true}
	if detail, err := en.responseDetail(q); err == nil || detail != nil {
		t.Fatal("read after rule revocation")
	}
	en.ruleRevocations = nil
	en.managed = map[string]*CredentialDisposition{r.Config.AuthID: {RunID: r.ID, RuleID: rule.ID, State: "disabled", UpstreamCondition: "unauthorized"}}
	cleared, err := en.clearRuleHistory()
	if err != nil || cleared.Archived != 1 || !en.runs[r.ID].HistoryCleared {
		t.Fatal("expected archived handling evidence", cleared, err)
	}
	checkStoredResponses(t, en, extra)
	if err := en.DeleteManualRun(manual.ID); err != nil {
		t.Fatal(err)
	}
	checkStoredResponses(t, en)
}

func TestResponseStoreBoundedFIFOAndPressure(t *testing.T) {
	en, _ := lifeFixture(t)
	en.cfg.MaxStorageBytes = 4 << 20
	now := en.now()
	r := &Run{ID: ID(), Source: "manual_test", Status: "failed", CreatedAt: now, CompletedAt: &now}
	body := strings.Repeat("x", (256<<10)-responseOverhead)
	old := addStoredResponse(t, en, r, "a", body, false)
	middle := addStoredResponse(t, en, r, "b", body, true)
	checkStoredResponses(t, en, old, middle)
	latest := addStoredResponse(t, en, r, "c", body, false)
	checkStoredResponses(t, en, middle, latest)
	q := url.Values{"id": {r.ID}, "ref": {old.ID}}
	if res := ruleAPI(en, "GET", "/runs/response", "", q); res.StatusCode != 404 {
		t.Fatal("evicted body remains visible")
	}
	tooLarge := addStoredResponse(t, en, r, "d", strings.Repeat("y", 512<<10), false)
	var persisted Run
	if err := en.store.Get("runs", r.ID, &persisted); err != nil || len(persisted.Samples) != 3 ||
		persisted.Samples[2].ResponseCapture.Unavailable != "capacity" || tooLarge.ID != "" || tooLarge.StoredBytes != 0 ||
		en.fault != nil || en.storageAdmission() != nil {
		t.Fatal("oversized diagnostic prevented an ordinary sample commit", err)
	}
	checkStoredResponses(t, en, middle, latest)
	if err := en.store.Write(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte(responseBucket))
		before := b.Sequence()
		p := &pendingResponse{runID: r.ID, capture: &ResponseCapture{ID: ID()}, body: "pressure"}
		used := tx.Size() - int64(tx.DB().Stats().FreePageN)*int64(tx.DB().Info().PageSize)
		if err := saveResponse(tx, p, used+1); err != nil {
			return err
		}
		if b.Sequence() >= before || p.capture.Unavailable != "capacity" || p.capture.ID != "" {
			t.Fatal("storage pressure did not release old diagnostics and skip the new one")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestResponseStorePagedRemovalIsAtomic(t *testing.T) {
	en, _ := lifeFixture(t)
	const runID = "paged"
	var captures []*ResponseCapture
	if err := en.store.Write(func(tx *bolt.Tx) error {
		for range 256 {
			c := &ResponseCapture{ID: ID()}
			captures = append(captures, c)
			if err := saveResponse(tx, &pendingResponse{runID: runID, capture: c, body: "data"}, en.cfg.MaxStorageBytes); err != nil {
				return err
			}
		}
		return put(tx, "runs", runID, &Run{ID: runID, Source: "manual_test", Status: "failed"})
	}); err != nil {
		t.Fatal(err)
	}
	abort := errors.New("synthetic rollback")
	if err := en.store.Write(func(tx *bolt.Tx) error {
		if err := saveResponse(tx, &pendingResponse{runID: "uncommitted", capture: &ResponseCapture{ID: ID()}, body: "discard"}, en.cfg.MaxStorageBytes); err != nil {
			return err
		}
		if err := deleteQualityTaskRow(tx, "runs", runID); err != nil {
			return err
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	checkStoredResponses(t, en, captures...)
	if err := en.store.Write(func(tx *bolt.Tx) error {
		return trimResponseBytes(tx.Bucket([]byte(responseBucket)), 64*(responseOverhead+4))
	}); err != nil {
		t.Fatal(err)
	}
	checkStoredResponses(t, en, captures[192:]...)
	if err := en.store.Write(func(tx *bolt.Tx) error { return deleteQualityTaskRow(tx, "runs", runID) }); err != nil {
		t.Fatal(err)
	}
	checkStoredResponses(t, en)
}
