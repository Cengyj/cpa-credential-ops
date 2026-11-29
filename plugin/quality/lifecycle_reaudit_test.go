package quality

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type finalSnapshotGate struct {
	*NativeHost
	engine          *Engine
	runID           string
	entered, resume chan struct{}
	used            atomic.Bool
}

func (h *finalSnapshotGate) CredentialSnapshot(ctx context.Context, id, index string) (CredentialSnapshot, error) {
	h.engine.mu.Lock()
	run := h.engine.runs[h.runID]
	final := run != nil && run.Status == "completed"
	h.engine.mu.Unlock()
	if final && h.used.CompareAndSwap(false, true) {
		close(h.entered)
		select {
		case <-ctx.Done():
			return CredentialSnapshot{}, ctx.Err()
		case <-h.resume:
		}
	}
	return h.NativeHost.CredentialSnapshot(ctx, id, index)
}

func TestFinalDecisionPreservesNewerScheduleCursor(t *testing.T) {
	f := managementTestFixture(t)
	f.add("two")
	rule := f.rule(t, disableCredential, true, false)
	rule.Cron = "*/5 * * * *"
	rule, err := f.engine.saveRule(t.Context(), *rule, true, "start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.engine.dispatchRule(t.Context(), rule.ID, rule.Revision, false); err != nil {
		t.Fatal(err)
	}
	f.engine.mu.Lock()
	task := f.engine.nextRunnableLocked()
	due := f.engine.rules[rule.ID].NextRun
	f.engine.mu.Unlock()
	if task == nil {
		t.Fatal("fixture did not admit its initial task")
	}
	gate := &finalSnapshotGate{NativeHost: f.host, engine: f.engine, runID: task.id, entered: make(chan struct{}), resume: make(chan struct{})}
	f.engine.host = gate
	done := make(chan struct{})
	go func() {
		f.engine.executeTask(task)
		close(done)
	}()
	select {
	case <-gate.entered:
	case <-done:
		t.Fatal("initial task did not read its final decision snapshot")
	case <-time.After(3 * time.Second):
		close(gate.resume)
		<-done
		t.Fatal("initial task did not reach its final decision snapshot")
	}
	check, readErr := f.engine.Run(task.id)
	row, taskErr := f.engine.TaskProvider().Detail("quality_run:" + task.id)
	if readErr != nil || check.Status != "completed" || check.ActionStatus != policyCheckPending || taskErr != nil || !row.Active || row.CompletedAt != nil || row.Stage != policyCheckPending {
		close(gate.resume)
		<-done
		t.Fatal("final verification looked terminal", check, readErr, row, taskErr)
	}
	cleared, clearErr := f.engine.clearRuleHistory()
	if clearErr != nil || cleared.Deleted != 0 || cleared.Kept != 2 {
		close(gate.resume)
		<-done
		t.Fatal("history clear lost a checking or queued run", cleared, clearErr)
	}
	f.engine.Tick(due)
	f.engine.mu.Lock()
	advanced := f.engine.rules[rule.ID].NextRun
	f.engine.mu.Unlock()
	if err := f.engine.Review(task.id, 0, "correct", "review saved during final read"); err != nil {
		close(gate.resume)
		<-done
		t.Fatal(err)
	}
	close(gate.resume)
	<-done
	f.engine.mu.Lock()
	after := f.engine.rules[rule.ID].NextRun
	f.engine.mu.Unlock()
	if !advanced.After(due) {
		t.Fatal("Tick did not advance its durable cursor while the old decision waited")
	}
	if !after.Equal(advanced) {
		t.Fatalf("late decision rewound schedule: due=%s tick=%s final=%s", due, advanced, after)
	}
	var persisted Rule
	if err := f.engine.store.Get("rules", rule.ID, &persisted); err != nil || !persisted.NextRun.Equal(advanced) {
		t.Fatal("the advanced scheduling cursor was not preserved durably", err)
	}
	if got := f.engine.runs[task.id].Samples[0].ReviewNote; got != "review saved during final read" {
		t.Fatalf("late decision replaced the current human review: %q", got)
	}
	if result, err := f.engine.Run(task.id); err != nil || result.ActionStatus == policyCheckPending {
		t.Fatal("final verification stayed pending", result, err)
	}
	if len(f.patches) != 0 || f.deletes != 0 {
		t.Fatal("correct answers unexpectedly mutated CPA")
	}
}

func TestFinalDecisionDoesNotRestoreRevokedScheduleRemainder(t *testing.T) {
	f := managementTestFixture(t)
	f.add("two")
	settings := f.engine.Config()
	settings.SchedulingEnabled = true
	if err := f.engine.UpdateConfig(settings); err != nil {
		t.Fatal(err)
	}
	rule := f.rule(t, disableCredential, true, false)
	rule.Cron = "*/5 * * * *"
	rule, err := f.engine.saveRule(t.Context(), *rule, true, "start")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.engine.PrepareCredentialLogin(t.Context(), CredentialLoginPrepareRequest{
		AuthID: "two", PreparationID: "waiting-account", ExpectedIdentity: "same-two",
	}); err != nil {
		t.Fatal(err)
	}
	due := f.engine.rules[rule.ID].NextRun
	f.engine.Tick(due)
	f.engine.mu.Lock()
	task := f.engine.nextRunnableLocked()
	pending := cloneValue(f.engine.rules[rule.ID].PendingSchedule)
	f.engine.mu.Unlock()
	if task == nil || task.frozen.AuthID != "one" || pending == nil || len(pending.WaitingLogins) != 1 {
		t.Fatal("fixture did not record its partial scheduled round", pending)
	}
	gate := &finalSnapshotGate{NativeHost: f.host, engine: f.engine, runID: task.id, entered: make(chan struct{}), resume: make(chan struct{})}
	f.engine.host = gate
	done := make(chan struct{})
	go func() {
		f.engine.executeTask(task)
		close(done)
	}()
	select {
	case <-gate.entered:
	case <-done:
		t.Fatal("initial task did not read its final decision snapshot")
	case <-time.After(3 * time.Second):
		close(gate.resume)
		<-done
		t.Fatal("initial task did not reach its final decision snapshot")
	}
	settings.SchedulingEnabled = false
	if err := f.engine.UpdateConfig(settings); err != nil {
		close(gate.resume)
		<-done
		t.Fatal(err)
	}
	f.engine.mu.Lock()
	revoked := f.engine.rules[rule.ID].PendingSchedule == nil && !f.engine.timerAllowed(f.engine.rules[rule.ID])
	f.engine.mu.Unlock()
	close(gate.resume)
	<-done
	f.engine.mu.Lock()
	after := cloneRule(f.engine.rules[rule.ID])
	f.engine.mu.Unlock()
	if !revoked || after.PendingSchedule != nil {
		t.Fatal("late result restored a revoked scheduling remainder", after.PendingSchedule)
	}
	var persisted Rule
	if err := f.engine.store.Get("rules", rule.ID, &persisted); err != nil || persisted.PendingSchedule != nil {
		t.Fatal("the revoked remainder was not cleared durably", err)
	}
	if err := f.engine.FinishCredentialLogin("two", "waiting-account", "same-two", "committed"); err != nil {
		t.Fatal(err)
	}
	f.engine.Tick(due.Add(2 * time.Second))
	if len(f.engine.runs) != 1 || f.engine.nextRunnableLocked() != nil || len(f.patches) != 0 {
		t.Fatal("revoked remainder was dispatched again")
	}
}

func TestParallelFinalDecisionsKeepNewestCompletedRun(t *testing.T) {
	f := managementTestFixture(t)
	f.add("two")
	rule := f.rule(t, disableCredential, true, false)
	if _, err := f.engine.dispatchRule(t.Context(), rule.ID, rule.Revision, false); err != nil {
		t.Fatal(err)
	}
	f.engine.mu.Lock()
	first := f.engine.nextRunnableLocked()
	f.engine.mu.Unlock()
	if first == nil {
		t.Fatal("fixture did not admit the first task")
	}
	gate := &finalSnapshotGate{NativeHost: f.host, engine: f.engine, runID: first.id, entered: make(chan struct{}), resume: make(chan struct{})}
	f.engine.host = gate
	done := make(chan struct{})
	go func() {
		f.engine.executeTask(first)
		close(done)
	}()
	select {
	case <-gate.entered:
	case <-done:
		t.Fatal("first task did not read its final decision snapshot")
	case <-time.After(3 * time.Second):
		close(gate.resume)
		<-done
		t.Fatal("first task did not reach its final decision snapshot")
	}
	f.engine.mu.Lock()
	second := f.engine.nextRunnableLocked()
	f.engine.mu.Unlock()
	if second == nil {
		close(gate.resume)
		<-done
		t.Fatal("fixture did not admit its independent second task")
	}
	f.engine.executeTask(second)
	close(gate.resume)
	<-done
	if f.engine.rules[rule.ID].LastRun != second.id {
		t.Fatal("older final decision replaced the newer completed result reference")
	}
}

func TestProviderDecisionPreservesNewerScheduleCursor(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en, _, _ := scopeFixture(t)
	en.host, en.rules = f.host, map[string]*Rule{}
	config := lifeConfig()
	config.AuthID, config.Provider, config.Models = "", "", []string{"alias"}
	rule, err := en.saveRule(t.Context(), Rule{Name: "provider-schedule", Enabled: true,
		RunConfig: config, TargetScope: scopeAll, ObjectTypes: []string{objectProvider},
		Action: disableCredential, Cron: "*/5 * * * *"}, false, "start")
	if err != nil {
		t.Fatal(err)
	}
	f.answer = "5"
	if _, err := en.dispatchRule(t.Context(), rule.ID, rule.Revision, false); err != nil {
		t.Fatal(err)
	}
	en.mu.Lock()
	task := en.nextRunnableLocked()
	due := en.rules[rule.ID].NextRun
	en.mu.Unlock()
	if task == nil {
		t.Fatal("fixture did not admit its initial provider task")
	}
	gate := &finalSnapshotGate{NativeHost: f.host, engine: en, runID: task.id, entered: make(chan struct{}), resume: make(chan struct{})}
	en.host = gate
	done := make(chan struct{})
	go func() {
		en.executeTask(task)
		close(done)
	}()
	select {
	case <-gate.entered:
	case <-done:
		t.Fatal("provider task did not read its final decision snapshot")
	case <-time.After(3 * time.Second):
		close(gate.resume)
		<-done
		t.Fatal("provider task did not reach its final decision snapshot")
	}
	en.Tick(due)
	en.mu.Lock()
	advanced := en.rules[rule.ID].NextRun
	en.mu.Unlock()
	close(gate.resume)
	<-done
	en.mu.Lock()
	after := en.rules[rule.ID].NextRun
	en.mu.Unlock()
	if !advanced.After(due) || !after.Equal(advanced) || f.writes != 1 || en.runs[task.id].ActionStatus != "credential_suspended" {
		t.Fatalf("provider decision replaced newer scheduling or lost its own result: due=%s tick=%s final=%s writes=%d", due, advanced, after, f.writes)
	}
}

func TestAccountPreparationReconcilesEndedOrdinaryHistory(t *testing.T) {
	for _, state := range []string{"disabled", "attention", "deleted", "disable_pending", "restore_pending"} {
		t.Run(state, func(t *testing.T) {
			f := managementTestFixture(t)
			rule := f.rule(t, disableCredential, false, false)
			f.answers["a"] = "5"
			if _, err := f.round(t, rule); err != nil || !f.entries["one"].Disabled {
				t.Fatal("fixture did not disable its credential", err)
			}
			old := *f.engine.managed["one"]
			old.State = state
			if state == "deleted" {
				old.Operation = deleteCredential
			}
			change := changes()
			change.disposition = &old
			if err := f.engine.commitLocked(change); err != nil {
				t.Fatal(err)
			}
			entry := f.entries["one"]
			entry.Disabled, entry.Status = false, "active"
			entry.UpdatedAt = entry.UpdatedAt.Add(time.Second)
			f.entries["one"] = entry
			probes := f.probes
			reply, err := f.engine.PrepareCredentialLogin(t.Context(), CredentialLoginPrepareRequest{
				AuthID: "one", PreparationID: "explicit-new-login", ExpectedIdentity: "same-account",
			})
			if err != nil || !reply.Ready || activeDisposition(f.engine.managed["one"]) {
				t.Fatal("current enabled credential remained blocked by ended ordinary history", reply, err)
			}
			if f.probes != probes || len(f.patches) != 1 || f.deletes != 0 {
				t.Fatal("account preparation must only reconcile and reserve the credential")
			}
		})
	}
}

func TestRuleEditReconcilesEndedOrdinaryHistory(t *testing.T) {
	for _, state := range []string{"disabled", "attention", "disable_pending", "restore_pending"} {
		t.Run(state, func(t *testing.T) {
			f := managementTestFixture(t)
			rule := f.rule(t, disableCredential, false, false)
			f.answers["a"] = "5"
			if _, err := f.round(t, rule); err != nil || !f.entries["one"].Disabled {
				t.Fatal("fixture did not disable its credential", err)
			}
			old := *f.engine.managed["one"]
			old.State = state
			change := changes()
			change.disposition = &old
			if err := f.engine.commitLocked(change); err != nil {
				t.Fatal(err)
			}
			entry := f.entries["one"]
			entry.Disabled, entry.Status = false, "active"
			entry.UpdatedAt = entry.UpdatedAt.Add(time.Second)
			f.entries["one"] = entry
			rule.Action = "observe_only"
			updated, err := f.engine.SaveRule(t.Context(), *rule, true)
			if err != nil || updated.Action != "observe_only" || activeDisposition(f.engine.managed["one"]) {
				t.Fatal("current enabled credential still prevented its rule edit", updated, err)
			}
			if len(f.patches) != 1 || f.deletes != 0 {
				t.Fatal("rule edit rewrote the already enabled credential")
			}
		})
	}
}

func TestStartupFinalizesInterruptedReadOnlyPolicyCheck(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, true, false)
	now := f.engine.now()
	run := &Run{ID: "completed-models", Source: "scheduled_probe", Status: "completed", CreatedAt: now, CompletedAt: &now,
		Config: Frozen{RuleID: rule.ID, RuleRevision: rule.Revision}, ActionStatus: policyCheckPending,
		Samples: []Sample{{ExecutionStatus: "completed", QualityVerdict: "incorrect"}}}
	if err := f.engine.store.Put("runs", run.ID, run); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.engine.load(); err != nil {
			t.Fatal(err)
		}
		current, err := f.engine.Run(run.ID)
		if err != nil || current.ActionStatus != policyCheckInterrupted || len(current.Samples) != 1 || !current.CompletedAt.Equal(now) {
			t.Fatal(current, err)
		}
		task, err := f.engine.TaskProvider().Detail("quality_run:" + run.ID)
		if err != nil || task.Active || !task.NeedsAttention || task.Stage != policyCheckInterrupted {
			t.Fatal(task, err)
		}
	}
	if len(f.patches) != 0 || f.deletes != 0 || f.probes != 0 {
		t.Fatal("replayed an interrupted policy check")
	}
}
