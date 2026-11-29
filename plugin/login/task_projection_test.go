package login

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
	bolt "go.etcd.io/bbolt"
)

func TestAccountTaskDiscoveryBeyond200WithoutLiveSessionsOrSDK(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "accounts"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.db.Close()
	base := time.Now().UTC()
	if err := j.db.Update(func(tx *bolt.Tx) error {
		for i := 0; i < 257; i++ {
			r := historyJob(fmt.Sprintf("task-%03d", i), "fixture-account", uint64(i), base.Add(time.Duration(i)*time.Second))
			r.View.Email = "private@example.invalid"
			r.View.AuthorizationURL = "https://private.invalid/?token=private-token"
			r.LogEntries = []LogEntry{{ErrorReason: "private diagnostic"}}
			if err := putGob(tx, "jobs", r.View.ID, r); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := &Service{journal: j, ctx: context.Background()}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accountMu.Lock()
	defer s.accountMu.Unlock()
	query := url.Values{"limit": {"100"}}
	count := 0
	for {
		page, err := taskquery.Query(query, []taskquery.Provider{s.TaskProvider()}, base)
		if err != nil {
			t.Fatal(err)
		}
		if page.Partial {
			t.Fatal("account task reads need live state or SDK")
		}
		count += len(page.Items)
		raw, _ := json.Marshal(page)
		if strings.Contains(string(raw), "private") {
			t.Fatal("projection exposed private display or diagnostic data")
		}
		if !page.HasMore {
			break
		}
		query.Set("cursor", page.NextCursor)
	}
	if count != 257 {
		t.Fatalf("history truncated: %d", count)
	}
}

func TestAccountTaskProjectionPreservesSecurityPartialSuccessAndUnknown(t *testing.T) {
	record := storedJob{View: Job{ID: "security", Action: "reset_totp", Status: "security_uncertain", TOTPReset: true, SecurityStatus: "uncertain"}}
	row := jobTask(record)
	if !row.NeedsAttention || !row.OutcomeUnknown || row.Progress.Unknown != 1 || !strings.Contains(row.Summary, "新 2FA 已保存") {
		t.Fatalf("lost partial security evidence: %#v", row)
	}
	record.View = Job{ID: "login", Status: "succeeded"}
	row = jobTask(record)
	if strings.Contains(row.Summary, "已保存") || row.Disposition != "" {
		t.Fatal("login completion falsely claimed upload")
	}
	record.View = Job{ID: "candidate", Status: "awaiting_commit"}
	row = jobTask(record)
	if !row.NeedsAttention || row.Stage != "waiting_user_input" || !strings.Contains(row.Summary, "等待确认候选凭证") {
		t.Fatal("manual candidate confirmation was hidden as background execution")
	}
	record.View = Job{ID: "cancelled", Status: "cancelled"}
	row = jobTask(record)
	if row.Active || row.Progress.Cancelled != 1 || row.Progress.Failed != 0 || row.Progress.Unknown != 0 {
		t.Fatal("confirmed cancellation was counted as an execution failure")
	}
	record.View.SecurityStatus = "uncertain"
	row = jobTask(record)
	if row.Progress.Unknown != 1 || row.Progress.Cancelled != 0 || !row.NeedsAttention {
		t.Fatal("cancellation masked an unresolved security operation")
	}
}

func TestAccountTaskIndexRebuildLeavesOriginalJobBytesUntouched(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "accounts")
	j, err := openJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	r := historyJob("source", "account", 1, time.Now())
	if err := j.save(r); err != nil {
		t.Fatal(err)
	}
	var before []byte
	if err := j.db.Update(func(tx *bolt.Tx) error {
		before = bytes.Clone(tx.Bucket([]byte("jobs")).Get([]byte(r.View.ID)))
		return tx.DeleteBucket([]byte(taskquery.IndexBucket))
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.db.Close(); err != nil {
		t.Fatal(err)
	}
	j, err = openJournal(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer j.db.Close()
	if err := j.db.View(func(tx *bolt.Tx) error {
		if !bytes.Equal(before, tx.Bucket([]byte("jobs")).Get([]byte(r.View.ID))) {
			t.Fatal("derived index changed source job")
		}
		row, err := taskquery.FindIndex(tx, "account_job:source")
		if err == nil && row.Status != "cancelled" {
			t.Fatal("rebuild changed state")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoveredBatchDetailsPaginateOnlySafeOutcomeFields(t *testing.T) {
	j, err := openJournal(filepath.Join(t.TempDir(), "accounts"))
	if err != nil {
		t.Fatal(err)
	}
	defer j.db.Close()
	id := j.fingerprint("private-original-command")
	v := batchReceipt{Kind: "conversion", Status: "completed", Total: 205, Completed: 205}
	enabled := true
	for i := 0; i < 205; i++ {
		v.Items = append(v.Items, batchOutcome{Index: i, Status: "uploaded", Filename: "private@example.invalid.json", AuthID: "private-auth", CommitRef: "private-receipt", Enabled: &enabled})
	}
	v.Items[101].Status = "failed"
	v.Items[101].Code = "private raw diagnostic"
	v.Items[102].Status = "existing"
	v.Items[102].Code = "conversion_previously_uploaded"
	v.Items[103].Status, v.Items[103].Code = "failed", "cancelled"
	if err := j.acceptAccountBatch(id, "fixture-fingerprint", v); err != nil {
		t.Fatal(err)
	}
	s := &Service{journal: j, ctx: context.Background()}
	providers := []taskquery.Provider{s.TaskProvider()}
	listed, err := taskquery.Query(url.Values{}, providers, time.Now())
	if err != nil || listed.Partial || len(listed.Items) != 1 || listed.Items[0].ResultPage != nil {
		t.Fatal("batch outcomes downloaded with list", err)
	}
	request := pluginapi.ManagementRequest{Method: "GET", Path: "/v0/management/plugins/model-quality/tasks/detail", Query: url.Values{"ref": {"account_batch:" + id}, "result_offset": {"100"}, "result_limit": {"100"}}}
	response := taskquery.Handle(request, providers)
	if response.StatusCode != 200 {
		t.Fatal(response.StatusCode, string(response.Body))
	}
	var detail taskquery.Summary
	if err := json.Unmarshal(response.Body, &detail); err != nil {
		t.Fatal(err)
	}
	page := detail.ResultPage
	if page == nil || page.Total != 205 || len(page.Items) != 100 || page.Offset != 100 || !page.HasMore || page.NextOffset == nil || *page.NextOffset != 200 || page.Items[0].Index != 100 || page.Items[1].Status != "failed" {
		t.Fatalf("incorrect detail page: %#v", page)
	}
	if detail.OutcomeUnknown || detail.Progress.Unknown != 0 || page.Items[2].Status != "existing" || page.Items[2].Code != "conversion_previously_uploaded" {
		t.Fatal("confirmed existing conversion was presented as unknown")
	}
	if detail.Progress.Failed != 1 || detail.Progress.Cancelled != 1 || page.Items[3].Status != "cancelled" {
		t.Fatal("confirmed per-item cancellation was presented as an execution failure")
	}
	if strings.Contains(string(response.Body), "private") {
		t.Fatal("detail exposed credential locator, original command, commit reference or raw diagnostic")
	}
	request.Query.Set("result_offset", "200")
	response = taskquery.Handle(request, providers)
	if err := json.Unmarshal(response.Body, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.ResultPage.HasMore || len(detail.ResultPage.Items) != 5 {
		t.Fatal("last detail page is incomplete")
	}
	request.Query.Set("result_limit", "101")
	if response = taskquery.Handle(request, providers); response.StatusCode != 400 {
		t.Fatal("unbounded detail page accepted")
	}
}
