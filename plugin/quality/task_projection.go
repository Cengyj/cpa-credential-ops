package quality

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Cengyj/cpa-credential-ops/plugin/taskquery"
	"github.com/MoeForge/moego/json"
	bolt "go.etcd.io/bbolt"
)

func taskTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func taskModels(models []string) string {
	label := strings.Join(models[:min(2, len(models))], " · ")
	if len(models) > 2 {
		label += fmt.Sprintf(" 等 %d 个模型", len(models))
	}
	if len(label) > 256 {
		end := 256
		for !utf8.RuneStart(label[end]) {
			end--
		}
		label = label[:end] + "…"
	}
	return label
}

func runTask(r *Run) *taskquery.Summary {
	if r.HistoryCleared {
		return nil
	}
	row := &taskquery.Summary{Ref: "quality_run:" + r.ID, ID: r.ID, Domain: "quality", Kind: r.Source, Source: "manual", Status: r.Status, Stage: r.Status, CreatedAt: taskTime(r.CreatedAt), CompletedAt: r.CompletedAt, UpdatedAt: r.CompletedAt, AllowedActions: []string{"view"}, Object: taskquery.Object{ID: r.Config.AuthID, Label: "凭证测试"}, Disposition: r.ActionStatus, DetailPath: "/runs/detail?id=" + url.QueryEscape(r.ID), Href: "#manual?run=" + url.QueryEscape(r.ID)}
	if r.Config.ProviderName != "" {
		row.Object.Label = "提供商测试"
	}
	if models := taskModels(r.Config.Models); models != "" {
		row.Object.Label += " · " + models
	}
	if r.Source != "manual_test" {
		row.Href = "#operations?run=" + url.QueryEscape(r.ID)
	}
	if r.Config.Scheduled {
		row.Source = "scheduled"
	}
	row.Active = r.Status == "queued" || r.Status == "running"
	if r.CancelRequested && row.Active {
		row.Stage = "cancelling"
	}
	total := len(r.Config.Models) * r.Config.Samples
	if total > 0 {
		row.Progress.Total = &total
	}
	row.Quality = &taskquery.Quality{}
	for _, sample := range r.Samples {
		switch sample.ExecutionStatus {
		case "completed", "succeeded":
			row.Progress.Succeeded++
			row.Progress.Completed++
		case "cancelled":
			row.Progress.Cancelled++
			row.Progress.Completed++
		case "failed", "error", "interrupted":
			row.Progress.Failed++
			row.Progress.Completed++
		case "queued", "running":
		default:
			row.Progress.Unknown++
			row.Progress.Completed++
		}
		verdict := sample.QualityVerdict
		if sample.Review != "" {
			verdict = sample.Review
		}
		if sample.ExecutionStatus != "completed" || sample.Error != "" {
			verdict = "unknown"
		}
		switch verdict {
		case "correct":
			row.Quality.Correct++
		case "incorrect":
			row.Quality.Incorrect++
		default:
			row.Quality.Unknown++
		}
	}
	// Pruned evidence is not retroactively counted as successful execution.
	row.Progress.Unknown += r.PrunedSamples
	row.Progress.Completed += r.PrunedSamples
	row.Quality.Unknown += r.PrunedSamples
	interrupted := r.Status == "interrupted"
	unsubmitted := interrupted && r.InterruptedBeforeDispatch
	row.OutcomeUnknown = interrupted && !unsubmitted || r.ActionStatus == "credential_action_uncertain" || strings.Contains(r.ActionStatus, "unknown") || strings.Contains(r.ActionStatus, "verification")
	row.NeedsAttention = interrupted || row.Progress.Failed > 0 || row.OutcomeUnknown || r.ActionStatus == "credential_action_attention" || r.Status == "failed" || r.BlockReason != "" || row.Quality.Incorrect > 0
	if unsubmitted {
		row.Summary = interruptedBeforeDispatchMessage
	} else if row.Active {
		row.Summary = fmt.Sprintf("后台执行，已结束 %d 项", row.Progress.Completed)
	} else {
		row.Summary = fmt.Sprintf("已结束，%d 项执行成功，%d 项失败，%d 项未知", row.Progress.Succeeded, row.Progress.Failed, row.Progress.Unknown)
		if row.Progress.Cancelled > 0 {
			row.Summary += fmt.Sprintf("，%d 项已取消", row.Progress.Cancelled)
		}
	}
	if r.ActionStatus == policyCheckPending || pendingCredentialAction(r.ActionStatus) != "" {
		row.Active, row.Status, row.Stage, row.CompletedAt = true, "running", r.ActionStatus, nil
		if r.ActionStatus == policyCheckPending {
			row.Summary = "样本执行已结束，正在核对处置条件"
		} else {
			row.Summary = "样本执行已结束，正在等待 CPA 确认处置结果"
		}
	}
	if r.ActionStatus == policyCheckInterrupted {
		row.Stage, row.NeedsAttention = policyCheckInterrupted, true
		row.Summary = "样本执行已结束，处置核对已中断"
	}
	if r.Status == "skipped" {
		row.Summary = "已跳过；未发起模型调用"
	}
	if r.BlockReason != "" {
		row.BlockedReason = "see_run_detail"
	}
	return row
}

func commandTask(r *ruleCommandRecord) *taskquery.Summary {
	if r.AliasOf != "" || r.State == "consumed" || r.RuleID == "" || r.Kind != "run" && r.Kind != "delete" {
		return nil
	}
	row := &taskquery.Summary{Ref: "rule_command:" + r.Key, ID: r.Key, Domain: "quality", Kind: "rule_dispatch", Source: "manual", Status: r.State, Stage: r.State, Object: taskquery.Object{ID: r.RuleID, Label: "检测规则"}, AllowedActions: []string{"view"}, DetailPath: "/rules/commands?idempotency_key=" + url.QueryEscape(r.Key), Href: "#operations?command=" + url.QueryEscape(r.Key)}
	row.Active = r.State == "accepted" || r.State == "running"
	row.CreatedAt, row.StartedAt, row.UpdatedAt = r.CreatedAt, r.StartedAt, r.UpdatedAt
	if !row.Active {
		row.CompletedAt = r.UpdatedAt
	}
	row.OutcomeUnknown = r.State == "awaiting_verification"
	row.NeedsAttention = row.OutcomeUnknown || r.State == "failed" || r.State == "interrupted"
	row.Summary = "规则派发；检测结果见关联任务"
	if r.Kind == "delete" {
		row.Kind, row.Summary = "rule_delete", "正在停止规则并清理关联记录"
		if r.Deletion != nil {
			row.Stage, row.BlockedReason = r.Deletion.Stage, r.Deletion.WaitingReason
		}
		return row
	}
	if r.Result != nil {
		row.Summary = fmt.Sprintf("已派发 %d 项检测，跳过 %d 项；派发结束不代表检测结束", r.Result.Count, r.Result.Skipped)
		if r.ResultsCleared {
			row.Summary = fmt.Sprintf("已派发 %d 项检测，跳过 %d 项。检测记录已清理", r.Result.Count, r.Result.Skipped)
		} else if r.Result.RunID != "" {
			row.RelatedRefs = []string{"quality_run:" + r.Result.RunID}
		}
	}
	return row
}

func dispositionTask(d *CredentialDisposition) *taskquery.Summary {
	if d.ActionID == "" {
		return nil
	}
	// Each member has a stable detail link even when its siblings are replaced.
	ref := "quality_action:" + d.ActionID
	if d.Snapshot.ProviderMechanism == "group_disabled" {
		ref += ":" + fingerprint(d.AuthID)
	}
	row := &taskquery.Summary{Ref: ref, ID: d.ActionID, Domain: "quality", Kind: "credential_action", Object: taskquery.Object{ID: d.AuthID, Label: "凭证处置"}, Source: "", Status: d.State, Stage: d.State, CreatedAt: taskTime(d.CreatedAt), UpdatedAt: taskTime(d.UpdatedAt), Disposition: d.Operation, AllowedActions: []string{"view"}, DetailPath: "/tasks/detail?ref=" + url.QueryEscape(ref), Href: "#operations", Summary: "凭证处置记录；当前状态与原检测结论分开核对"}
	row.OutcomeUnknown = strings.Contains(d.State, "unknown") || strings.Contains(d.State, "verification") || d.State == "attention"
	row.Active = pendingCredentialAction(d.State) != ""
	row.NeedsAttention = row.OutcomeUnknown || d.State == "precondition_failed"
	if d.RunID != "" {
		row.ParentRef = "quality_run:" + d.RunID
	}
	return row
}

func qualityTask(bucket, key string, value any, raw []byte) (*taskquery.Summary, error) {
	switch {
	case bucket == "runs":
		var r Run
		switch v := value.(type) {
		case *Run:
			return runTask(v), nil
		case Run:
			return runTask(&v), nil
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		return runTask(&r), nil
	case bucket == ruleCommandsBucket:
		var r ruleCommandRecord
		if v, ok := value.(*ruleCommandRecord); ok {
			return commandTask(v), nil
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		return commandTask(&r), nil
	case bucket == "meta" && strings.HasPrefix(key, dispositionPrefix):
		var r CredentialDisposition
		if v, ok := value.(*CredentialDisposition); ok {
			return dispositionTask(v), nil
		}
		if err := json.Unmarshal(raw, &r); err != nil {
			return nil, err
		}
		return dispositionTask(&r), nil
	default:
		return nil, nil
	}
}

func updateQualityTaskIndex(tx *bolt.Tx, bucket, key string, value any, raw []byte) error {
	if bucket != "runs" && bucket != ruleCommandsBucket && (bucket != "meta" || !strings.HasPrefix(key, dispositionPrefix)) {
		return nil
	}
	row, err := qualityTask(bucket, key, value, raw)
	if err != nil {
		return err
	}
	return taskquery.PutIndex(tx, bucket, key, row)
}

func prepareQualityTaskIndex(tx *bolt.Tx) error {
	return taskquery.RebuildIndex(tx, []string{"runs", ruleCommandsBucket, "meta"}, func(name, key string, raw []byte) (*taskquery.Summary, error) {
		return qualityTask(name, key, nil, raw)
	})
}

// TaskProvider reads summaries in bbolt read transactions, outside the engine
// mutex and without SDK/network calls or loading answer bodies.
func (en *Engine) TaskProvider() taskquery.Provider {
	present := func(row taskquery.Summary) taskquery.Summary {
		if row.Active && (en.taskFault.Load() || en.ctx != nil && en.ctx.Err() != nil) {
			row.Status = "awaiting_verification"
			row.Stage = row.Status
			row.Active = false
			row.OutcomeUnknown = true
			row.NeedsAttention = true
			row.Summary = "存储写入未确认；恢复后按原任务核对"
		}
		return row
	}
	// Resolve the optional parent against the same snapshot as the action.
	// Cleared evidence can remain privately archived for reconciliation.
	resolveParent := func(tx *bolt.Tx, row *taskquery.Summary) error {
		id, ok := strings.CutPrefix(row.ParentRef, "quality_run:")
		if !ok {
			return nil
		}
		_, err := taskquery.ReadIndex(tx, "runs", id, row.ParentRef)
		if errors.Is(err, taskquery.ErrNotFound) {
			row.ParentRef = ""
			return nil
		}
		return err
	}
	read := func(emit func(taskquery.Summary) error) error {
		return en.store.db.View(func(tx *bolt.Tx) error {
			return taskquery.ScanIndex(tx, func(row taskquery.Summary) error {
				if err := resolveParent(tx, &row); err != nil {
					return err
				}
				return emit(present(row))
			})
		})
	}
	ordered := &taskquery.OrderedIndex{View: en.store.db.View, Available: func() bool { return !en.taskFault.Load() && (en.ctx == nil || en.ctx.Err() == nil) }, Resolve: resolveParent}
	return taskquery.Provider{Name: "quality", Scan: read, Ordered: ordered, Detail: func(ref string) (taskquery.Summary, error) {
		kind, id, _ := strings.Cut(ref, ":")
		if id == "" || kind != "quality_run" && kind != "rule_command" && kind != "quality_action" {
			return taskquery.Summary{}, taskquery.ErrNotFound
		}
		var row taskquery.Summary
		err := en.store.db.View(func(tx *bolt.Tx) error {
			var err error
			switch kind {
			case "quality_run":
				row, err = taskquery.ReadIndex(tx, "runs", id, ref)
			case "rule_command":
				primary, errLookup := ruleCommandTaskKey(tx, id)
				if errLookup != nil {
					return errLookup
				}
				row, err = taskquery.ReadIndex(tx, ruleCommandsBucket, primary, "rule_command:"+primary)
				if err == nil && primary != id {
					row.Ref, row.ID = ref, id
					row.DetailPath = "/rules/commands?idempotency_key=" + url.QueryEscape(id)
					row.Href = "#operations?command=" + url.QueryEscape(id)
				}
			case "quality_action":
				// Credential dispositions are stored by credential, not by action ID.
				row, err = actionTaskDetail(tx, ref, id)
			}
			if err == nil {
				err = resolveParent(tx, &row)
			}
			return err
		})
		return present(row), err
	}}
}

// The historical bare group link identifies the action rather than a
// particular member. Member links must never resolve to a sibling.
func actionTaskDetail(tx *bolt.Tx, ref, id string) (taskquery.Summary, error) {
	var exact, member taskquery.Summary
	err := taskquery.ScanSourceIndex(tx, "meta", dispositionPrefix, func(row taskquery.Summary) error {
		if row.Ref == ref {
			exact = row
		} else if row.Kind == "credential_action" && row.ID == id && strings.HasPrefix(row.Ref, ref+":") && (member.Ref == "" || row.Object.ID < member.Object.ID) {
			member = row
		}
		return nil
	})
	if err != nil {
		return taskquery.Summary{}, err
	}
	if exact.Ref != "" {
		return exact, nil
	}
	if member.Ref == "" {
		return taskquery.Summary{}, taskquery.ErrNotFound
	}
	member.Ref, member.DetailPath = ref, "/tasks/detail?ref="+url.QueryEscape(ref)
	member.Summary = "历史供应商组处置。此链接显示仍保留该动作记录的成员。"
	return member, nil
}

// Aliases share the original task projection. Validate both records and read
// that projection in the same snapshot as deletion or terminal cleanup.
func ruleCommandTaskKey(tx *bolt.Tx, key string) (string, error) {
	b := tx.Bucket([]byte(ruleCommandsBucket))
	if b == nil || b.Get([]byte(key)) == nil {
		return "", taskquery.ErrNotFound
	}
	var cmd ruleCommandRecord
	if err := json.Unmarshal(b.Get([]byte(key)), &cmd); err != nil {
		return "", err
	}
	if cmd.Key != key {
		return "", fmt.Errorf("invalid rule command identity")
	}
	if cmd.AliasOf == "" {
		return key, nil
	}
	var primary ruleCommandRecord
	if err := json.Unmarshal(b.Get([]byte(cmd.AliasOf)), &primary); err != nil {
		return "", err
	}
	if err := validateRuleDeleteAlias(&cmd, &primary); err != nil {
		return "", err
	}
	return primary.Key, nil
}

func deleteQualityTaskRow(tx *bolt.Tx, bucket, key string) error {
	if bucket == "runs" {
		if err := pruneRunResponses(tx, key, nil); err != nil {
			return err
		}
	}
	if bucket == ruleCommandsBucket {
		if err := updateRuleCommandIntegrity(tx, []byte(key), tx.Bucket([]byte(bucket)).Get([]byte(key)), nil); err != nil {
			return err
		}
	}
	if err := tx.Bucket([]byte(bucket)).Delete([]byte(key)); err != nil {
		return err
	}
	return taskquery.PutIndex(tx, bucket, key, nil)
}
