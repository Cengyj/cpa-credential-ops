package quality

import (
	"context"
	"fmt"
)

// A slow authority read must not write into a changed rule, configuration or
// credential login. Policy fields are checked again after reacquiring the lock.
type admissionFence struct {
	settings                    Config
	login, scheduling, revision uint64
	rule                        *Rule
}

func (en *Engine) admissionFenceLocked(rule *Rule) admissionFence {
	f := admissionFence{settings: en.cfg, login: en.loginGeneration, scheduling: en.scheduleGeneration, rule: rule}
	if rule != nil {
		f.revision = rule.Revision
	}
	return f
}

func (en *Engine) checkAdmissionFenceLocked(ctx context.Context, f admissionFence, ids []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := en.mutableLocked(); err != nil {
		return err
	}
	if en.cfg != f.settings || en.scheduleGeneration != f.scheduling || f.rule != nil && (en.rules[f.rule.ID] != f.rule || f.rule.Revision != f.revision) {
		return fmt.Errorf("conflict: rule or configuration changed during CPA verification")
	}
	for _, id := range ids {
		if hold := en.loginHolds[id]; hold != nil && hold.generation > f.login {
			return fmt.Errorf("conflict: credential login changed during CPA verification")
		}
	}
	return nil
}

func admissionReadLocked[T any](en *Engine, ctx context.Context, config RunConfig, rule *Rule, read func() (T, error)) (T, error) {
	f := en.admissionFenceLocked(rule)
	ids := dependencies(config)
	owners := make([]*CredentialDisposition, len(ids))
	for i, id := range ids {
		owners[i] = en.managed[id]
	}
	en.mu.Unlock()
	result, err := read()
	en.mu.Lock()
	if err == nil {
		err = en.checkAdmissionFenceLocked(ctx, f, ids)
	}
	if err == nil {
		for i, id := range ids {
			if en.managed[id] != owners[i] {
				err = fmt.Errorf("conflict: credential handling changed during CPA verification")
				break
			}
		}
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

func (en *Engine) readAdmissionTargetsLocked(ctx context.Context, read func(context.Context) ([]Target, error), config RunConfig, rule *Rule) ([]Target, error) {
	return admissionReadLocked(en, ctx, config, rule, func() ([]Target, error) {
		targets, err := read(ctx)
		if err == nil {
			err = en.verifyPersistent(ctx, config, targets)
		}
		return targets, err
	})
}

func (en *Engine) decisionCurrentLocked(run *Run, rule *Rule) bool {
	if run == nil || rule == nil || en.closed || en.fault != nil {
		return false
	}
	current, owner := en.runs[run.ID], en.rules[rule.ID]
	return current != nil && !current.CancelRequested && !current.HandlingEvidenceExpired && current.BlockReason == "" &&
		(current.Status == "completed" || current.Status == "skipped") && owner != nil && owner.Enabled &&
		owner.Revision == rule.Revision && !ruleDeleting(owner) && !en.ruleRevokedLocked(rule.ID) && ruleStatus(owner) == "detecting"
}

// Final side-effect reads release the engine lock and then recheck both the
// admission authorities and the specific completed evidence being consumed.
func decisionReadLocked[T any](en *Engine, ctx context.Context, run *Run, rule *Rule, read func() (T, error)) (T, error) {
	var zero T
	if !en.decisionCurrentLocked(run, rule) {
		return zero, fmt.Errorf("conflict: completed evidence is no longer admitted")
	}
	current := en.runs[run.ID]
	status, action := current.Status, current.ActionStatus
	result, err := admissionReadLocked(en, ctx, run.Config.RunConfig, en.rules[rule.ID], read)
	if err == nil && (!en.decisionCurrentLocked(run, rule) || en.runs[run.ID] != current ||
		current.Status != status || current.ActionStatus != action) {
		err = fmt.Errorf("conflict: completed evidence changed during CPA verification")
	}
	if err != nil {
		return zero, err
	}
	return result, nil
}

// A completed decision owns only its evidence counters and handling outcome.
// Scheduling, dispatch summaries and human reviews can advance during a slow
// authority read without changing the rule's configuration revision.
func (en *Engine) commitManagedDecisionLocked(c *changeSet, ruleID, runID string) error {
	if pending := c.rules[ruleID]; pending != nil {
		current := en.rules[ruleID]
		if current == nil || current.Revision != pending.Revision {
			return fmt.Errorf("conflict: rule changed during handling decision")
		}
		merged := cloneRule(current)
		merged.LastRun, merged.FailCount, merged.EvidenceSignature = pending.LastRun, pending.FailCount, pending.EvidenceSignature
		if latest, deciding := en.runs[current.LastRun], en.runs[pending.LastRun]; latest != nil && deciding != nil &&
			latest.CompletedAt != nil && deciding.CompletedAt != nil && !deciding.CompletedAt.After(*latest.CompletedAt) {
			merged.LastRun = current.LastRun
		}
		c.rules[ruleID] = merged
	}
	if pending, current := c.runs[runID], en.runs[runID]; pending != nil && current != nil {
		merged := cloneRun(current)
		merged.ActionStatus, merged.CredentialAction, merged.UpstreamCondition = pending.ActionStatus, pending.CredentialAction, pending.UpstreamCondition
		merged.HandlingEvidenceExpired = current.HandlingEvidenceExpired || pending.HandlingEvidenceExpired
		c.runs[runID] = merged
	}
	return en.commitLocked(c)
}
