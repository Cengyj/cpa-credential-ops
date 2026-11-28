package login

import (
	"bytes"
	"encoding/gob"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/cliproxyapi-plugins/model-quality/taskquery"
	bolt "go.etcd.io/bbolt"
)

func taskTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func deleteAccountTaskIndex(tx *bolt.Tx, bucket, key string) error {
	return taskquery.PutIndex(tx, bucket, key, nil)
}

func jobTask(record storedJob) *taskquery.Summary {
	if record.HistoryDeleted {
		return nil
	}
	v := record.View
	row := &taskquery.Summary{Ref: "account_job:" + v.ID, ID: v.ID, Domain: "accounts", Kind: "login", Source: "manual", Status: v.Status, Stage: v.Phase, CreatedAt: taskTime(record.Created), UpdatedAt: taskTime(record.Updated), Object: taskquery.Object{ID: v.AccountID, Label: v.MaskedEmail}, AllowedActions: []string{"view"}, DetailPath: "/login/detail?id=" + url.QueryEscape(v.ID), Href: "#login?job=" + url.QueryEscape(v.ID)}
	if row.Object.ID == "" {
		row.Object.ID = v.TargetAuthID
	}
	if row.Object.Label == "" {
		row.Object.Label = "登录账号"
	}
	if v.Automatic {
		row.Source = "scheduled"
	}
	if v.Action != "" {
		row.Kind = "security"
	}
	row.Active = !terminal(v.Status)
	if !row.Active {
		row.CompletedAt = taskTime(record.Updated)
	}
	row.OutcomeUnknown = v.Status == "security_uncertain" || v.Status == "commit_unknown" || v.Status == "saved_not_adopted" || v.SecurityStatus == "uncertain"
	row.NeedsAttention = row.OutcomeUnknown || v.Status == "failed" || v.Status == "interrupted" || v.Status == "conflict" || v.Status == "interaction_required" || v.Status == "waiting_browser" || v.Status == "awaiting_commit"
	if v.Status == "waiting_browser" || v.Status == "interaction_required" || v.Status == "awaiting_commit" {
		row.Stage = "waiting_user_input"
	}
	if row.Active {
		row.Summary = "后台执行；需要人工输入时请进入原任务"
	} else {
		switch v.Status {
		case "committed":
			row.Summary = "登录完成，凭证已保存"
			if v.CredentialEnabled {
				row.Summary += "并启用"
			}
		case "succeeded":
			row.Summary = "登录阶段完成；凭证保存与启用状态请查看详情"
		default:
			row.Summary = "任务已结束；请查看执行结果与已发生的操作"
		}
	}
	if row.Kind == "security" {
		row.Summary = "账号安全操作"
		if v.TOTPReset {
			row.Summary += "；新 2FA 已保存"
		}
		if v.DevicesLoggedOut {
			row.Summary += "；已退出所有设备"
		}
		if row.OutcomeUnknown {
			row.Summary += "；仍有操作结果待核对，不自动重试"
		}
	}
	if v.Status == "awaiting_commit" {
		row.Summary = "等待确认候选凭证；尚未保存，请进入原任务"
	} else if v.Status == "waiting_browser" {
		row.Summary = "等待人工授权；原任务仍保留在后台"
	}
	if !row.Active {
		one := 1
		row.Progress.Total = &one
		row.Progress.Completed = 1
		switch {
		case row.OutcomeUnknown:
			row.Progress.Unknown = 1
		case v.Status == "committed" || v.Status == "succeeded":
			row.Progress.Succeeded = 1
		default:
			row.Progress.Failed = 1
		}
	}
	return row
}

func batchTask(id string, v batchReceipt, created time.Time) *taskquery.Summary {
	total := v.Total
	row := &taskquery.Summary{Ref: "account_batch:" + id, ID: id, Domain: "accounts", Kind: v.Kind, Source: "manual", Status: v.Status, Stage: v.Status, CreatedAt: taskTime(created), Object: taskquery.Object{ID: v.InspectID, Label: "账号批次"}, AllowedActions: []string{"view"}, DetailPath: "/tasks/detail?ref=" + url.QueryEscape("account_batch:"+id), Href: "#tasks/" + url.PathEscape("account_batch:"+id), Progress: taskquery.Progress{Total: &total, Completed: v.Completed}}
	row.Active = v.active()
	row.StartedAt, row.UpdatedAt = v.StartedAt, v.UpdatedAt
	if !row.Active {
		row.CompletedAt = v.UpdatedAt
	}
	if v.CancelRequested && row.Active {
		row.Stage = "cancelling"
	}
	for _, item := range v.Items {
		switch item.Status {
		case "uploaded", "existing":
			row.Progress.Succeeded++
		case "failed":
			row.Progress.Failed++
		default:
			row.Progress.Unknown++
		}
	}
	if v.Kind == "inspection" {
		row.Progress.Succeeded = v.Completed
		row.Object.Label = "批量巡检"
	} else {
		row.Object.Label = "转换上传"
	}
	row.OutcomeUnknown = v.Status == "reconciliation_required" || row.Progress.Unknown > 0
	row.NeedsAttention = row.OutcomeUnknown || v.Status == "failed" || v.Status == "interrupted" || row.Progress.Failed > 0
	row.Summary = fmt.Sprintf("已处理 %d / %d 项，%d 项失败，%d 项待核对", v.Completed, v.Total, row.Progress.Failed, row.Progress.Unknown)
	return row
}

func updateAccountTaskIndex(tx *bolt.Tx, bucket, key string, value any, raw []byte) error {
	var row *taskquery.Summary
	switch bucket {
	case "jobs":
		record, ok := value.(storedJob)
		if !ok {
			if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&record); err != nil {
				return err
			}
		}
		row = jobTask(record)
	case batchBucket:
		record, ok := value.(batchReceipt)
		if !ok {
			if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&record); err != nil {
				return err
			}
		}
		var command idempotency
		if raw := tx.Bucket([]byte("idempotency")).Get([]byte(key)); raw != nil {
			if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&command); err != nil {
				return err
			}
		}
		row = batchTask(key, record, command.Created)
	default:
		return nil
	}
	return taskquery.PutIndex(tx, bucket, key, row)
}

// Rebuild only after journal integrity checks. Projection data never restores
// a missing command receipt or changes an interrupted operation's authority.
func prepareTaskIndex(tx *bolt.Tx) error {
	if err := taskquery.ResetIndex(tx); err != nil {
		return err
	}
	for _, name := range []string{"jobs", batchBucket} {
		b := tx.Bucket([]byte(name))
		if b == nil {
			continue
		}
		if err := b.ForEach(func(k, v []byte) error {
			if v == nil {
				return nil
			}
			return updateAccountTaskIndex(tx, name, string(k), nil, v)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) TaskProvider() taskquery.Provider {
	read := func(emit func(taskquery.Summary) error) error {
		return s.journal.db.View(func(tx *bolt.Tx) error {
			return taskquery.ScanIndex(tx, func(row taskquery.Summary) error {
				if s.ctx.Err() != nil && row.Active {
					row.Active = false
					row.Status = "awaiting_verification"
					row.Stage = row.Status
					row.OutcomeUnknown = true
					row.NeedsAttention = true
					row.Summary = "服务已停止；恢复后按原任务核对"
				}
				return emit(row)
			})
		})
	}
	detail := func(ref string) (taskquery.Summary, error) {
		if !strings.HasPrefix(ref, "account_job:") && !strings.HasPrefix(ref, "account_batch:") {
			return taskquery.Summary{}, taskquery.ErrNotFound
		}
		var result taskquery.Summary
		err := read(func(row taskquery.Summary) error {
			if row.Ref == ref {
				result = row
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		if result.Ref == "" {
			return result, taskquery.ErrNotFound
		}
		return result, nil
	}
	return taskquery.Provider{Name: "accounts", Scan: read, Detail: detail, DetailPage: func(ref string, offset, limit int) (taskquery.Summary, error) {
		if strings.HasPrefix(ref, "account_batch:") {
			return s.taskBatchDetail(strings.TrimPrefix(ref, "account_batch:"), offset, limit)
		}
		return detail(ref)
	}}
}

// Conversion receipts retain per-item outcomes, not the imported source or
// credential body. Read their public allowlist only on a bounded detail page.
func (s *Service) taskBatchDetail(id string, offset, limit int) (taskquery.Summary, error) {
	var row taskquery.Summary
	err := s.journal.db.View(func(tx *bolt.Tx) error {
		v, err := getBatch(tx, id)
		if errors.Is(err, errBatchMissing) {
			return taskquery.ErrNotFound
		}
		if err != nil {
			return err
		}
		var command idempotency
		raw := tx.Bucket([]byte("idempotency")).Get([]byte(id))
		if raw == nil || gob.NewDecoder(bytes.NewReader(raw)).Decode(&command) != nil || command.BatchVersion != 1 {
			return errors.New("storage_unavailable")
		}
		row = *batchTask(id, v, command.Created)
		if s.ctx.Err() != nil && row.Active {
			row.Active = false
			row.Status = "awaiting_verification"
			row.Stage = row.Status
			row.OutcomeUnknown = true
			row.NeedsAttention = true
		}
		start := min(offset, len(v.Items))
		end := start + min(limit, len(v.Items)-start)
		page := &taskquery.ResultPage{Items: []taskquery.Outcome{}, Offset: start, Limit: limit, Total: len(v.Items), HasMore: end < len(v.Items)}
		for _, item := range v.Items[start:end] {
			out := taskquery.Outcome{Index: item.Index, Status: item.Status, Enabled: item.Enabled}
			if item.Code != "" {
				switch item.Code {
				case "conversion_already_present", "conversion_previously_uploaded":
					out.Code = item.Code
				default:
					out.Code = SafeCode(errors.New(item.Code))
				}
			}
			page.Items = append(page.Items, out)
		}
		if page.HasMore {
			page.NextOffset = &end
		}
		row.ResultPage = page
		return nil
	})
	return row, err
}
