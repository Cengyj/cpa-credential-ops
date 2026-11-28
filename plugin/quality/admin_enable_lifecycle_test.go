package quality

import (
	"context"
	"testing"
	"time"
)

func TestBackgroundTickConvergesHistoricalOrdinaryDisposition(t *testing.T) {
	for _, scope := range []string{scopeAll, scopeAllCredentials, "single"} {
		for _, state := range []string{"disabled", "attention", "deleted", "disable_pending", "restore_pending"} {
			for _, source := range []string{"answer", "upstream-error"} {
				t.Run(scope+"/"+state+"/"+source, func(t *testing.T) {
					f := managementTestFixture(t)
					rule := f.rule(t, disableCredential, scope != "single", false)
					rule.TargetScope = scope
					rule.Cron = "*/5 * * * *"
					if source == "upstream-error" {
						rule.UpstreamErrorActions = map[string]string{"unauthorized": disableCredential}
						f.upstreamStatus = 401
					}
					rule, err := f.engine.saveRule(context.Background(), *rule, true, "start")
					if err != nil {
						t.Fatal(err)
					}
					f.answers["a"] = "5"
					if runs, err := f.round(t, rule); err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_suspended" {
						t.Fatal("initial ordinary suspension failed", runs, err)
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
					f.answers["a"] = "4"
					f.upstreamStatus = 0
					f.engine.Tick(f.engine.rules[rule.ID].NextRun)
					task := f.engine.nextRunnableLocked()
					if task == nil {
						t.Fatal("background tick did not admit the currently enabled credential", f.engine.managed["one"].State)
					}
					f.engine.executeTask(task)
					if got := f.engine.runs[task.id]; got.Status != "completed" || got.ActionStatus != "observe_only" ||
						activeDisposition(f.engine.managed["one"]) || len(f.patches) != 1 || f.deletes != 0 {
						t.Fatal("historical state blocked fresh evidence or wrote CPA again", got, f.patches)
					}
				})
			}
		}
	}
}

func TestEnabledObservationExpiresOnlyDependentEvidenceAndKeepsRuleIntent(t *testing.T) {
	f := managementTestFixture(t)
	f.add("two")
	one := f.rule(t, disableCredential, false, true)
	otherConfig := one.RunConfig
	otherConfig.AuthID = "two"
	two, err := f.engine.SaveRule(context.Background(), Rule{Name: "other", Enabled: true,
		RunConfig: otherConfig, Action: disableCredential}, false)
	if err != nil {
		t.Fatal(err)
	}
	f.answers["a"] = "5"
	first, err := f.round(t, one)
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	f.engine.rules[two.ID].FailCount, f.engine.rules[two.ID].EvidenceSignature = 7, "unrelated-evidence"
	otherRun := &Run{ID: "unrelated-history", Status: "completed", Config: Frozen{RunConfig: RunConfig{AuthID: "two"}}}
	f.engine.runs[otherRun.ID] = otherRun
	// Keep the user's stopped rule stopped; another active rule can observe the enablement.
	f.engine.rules[one.ID].Enabled = false
	f.engine.rules[one.ID].FailCount, f.engine.rules[one.ID].EvidenceSignature = 4, "old-evidence"
	entry := f.entries["one"]
	entry.Disabled, entry.Status = false, "active"
	entry.UpdatedAt = entry.UpdatedAt.Add(time.Second)
	f.entries["one"] = entry
	targets, err := f.host.Targets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.engine.mu.Lock()
	failures := f.engine.reconcileDirectoryLocked(context.Background(), targets, nil)
	f.engine.mu.Unlock()
	if len(failures) != 0 || f.engine.rules[one.ID].Enabled || f.engine.rules[one.ID].FailCount != 0 ||
		f.engine.rules[two.ID].FailCount != 7 || f.engine.rules[two.ID].EvidenceSignature != "unrelated-evidence" ||
		otherRun.HandlingEvidenceExpired || !f.engine.runs[first[0].ID].HandlingEvidenceExpired || len(f.patches) != 1 {
		t.Fatal("enablement changed unrelated state or rule intent", failures)
	}
	var persisted Run
	if err := f.engine.store.Get("runs", first[0].ID, &persisted); err != nil || !persisted.HandlingEvidenceExpired {
		t.Fatal("old evidence expiration was not durable", err)
	}
	f.engine.rules[one.ID].Enabled = true
	f.engine.mu.Lock()
	f.engine.decideLocked(first[0]) // A late caller still holds the pre-convergence copy.
	f.engine.mu.Unlock()
	if len(f.patches) != 1 || f.engine.runs[first[0].ID].ActionStatus != "credential_cycle_changed" ||
		!f.engine.runs[first[0].ID].HandlingEvidenceExpired {
		t.Fatal("late evidence reacquired permission after CPA enablement")
	}
	if fresh, err := f.round(t, one); err != nil || len(fresh) != 1 || fresh[0].ActionStatus != "credential_suspended" || len(f.patches) != 2 {
		t.Fatal("new evidence did not use the current policy", fresh, err)
	}
}

func TestLiveOrdinaryWriteBlocksObservationUntilRequestEnds(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, false, false)
	observer := f.rule(t, disableCredential, true, false)
	f.answers["a"] = "5"
	stalled := &stalledStatusWrites{NativeHost: f.host, entered: make(chan string, 1), resume: make(chan struct{})}
	f.engine.host = stalled
	done := make(chan error, 1)
	go func() {
		_, err := f.round(t, rule)
		done <- err
	}()
	<-stalled.entered
	f.engine.mu.Lock()
	live := len(f.engine.credentialWrites)
	before := f.engine.managed["one"]
	f.engine.mu.Unlock()
	if live != 1 || before.State != "disable_pending" {
		t.Fatal("live write ownership was not tracked")
	}
	receipt, err := f.engine.dispatchRule(context.Background(), observer.ID, observer.Revision, false)
	f.engine.mu.Lock()
	unchanged := f.engine.managed["one"] == before && len(f.engine.credentialWrites) == 1
	f.engine.mu.Unlock()
	close(stalled.resume)
	if writeErr := <-done; writeErr != nil {
		t.Fatal(writeErr)
	}
	if err != nil || len(receipt.PreflightDetails) == 0 || !unchanged || len(f.patches) != 1 {
		t.Fatal("a still-enabled pre-write snapshot retired the in-flight intent", receipt, err)
	}
	f.engine.mu.Lock()
	remaining := len(f.engine.credentialWrites)
	f.engine.mu.Unlock()
	if remaining != 0 {
		t.Fatal("completed write left an in-flight barrier")
	}
	entry := f.entries["one"]
	entry.Disabled, entry.Status = false, "active"
	entry.UpdatedAt = entry.UpdatedAt.Add(time.Second)
	f.entries["one"] = entry
	f.answers["a"] = "4"
	if rows, err := f.round(t, observer); err != nil || len(rows) != 1 || rows[0].ActionStatus != "observe_only" || len(f.patches) != 1 {
		t.Fatal("ended write prevented later admin enablement convergence", rows, err)
	}
}

func TestProviderBackgroundTickDoesNotInheritOldGroupBarrier(t *testing.T) {
	for _, scope := range []string{scopeAll, scopeAllCredentials, "single"} {
		for _, oldState := range []string{"disabled", "attention", "deleted", "disable_pending", "restore_pending"} {
			t.Run(scope+"/"+oldState, func(t *testing.T) {
				f := newConfigAdapterFixture(t)
				en, _, _ := scopeFixture(t)
				en.host = f.host
				en.rules = map[string]*Rule{}
				selected := f.codexSnapshot("single-key-one")
				config := lifeConfig()
				config.AuthID, config.Provider, config.Models = "", "", []string{"alias"}
				wantWrites := 2
				if scope == "single" {
					config.AuthID, config.Provider = selected.AuthID, selected.Provider
					wantWrites = 1
				}
				rule, err := en.saveRule(context.Background(), Rule{Name: "provider-current", Enabled: true,
					RunConfig: config, TargetScope: scope, ObjectTypes: []string{objectProvider},
					Action: disableCredential, Cron: "*/5 * * * *"}, false, "start")
				if err != nil {
					t.Fatal(err)
				}
				f.answer = "5"
				en.Tick(en.rules[rule.ID].NextRun)
				for task := en.nextRunnableLocked(); task != nil; task = en.nextRunnableLocked() {
					en.executeTask(task)
				}
				if f.writes != wantWrites || !f.codexSnapshot("single-key-one").Disabled {
					t.Fatal("the selected fixture routes should have been disabled", f.writes)
				}
				retired := *en.managed[selected.AuthID]
				retired.State, retired.Snapshot.ProviderMechanism = oldState, "group_disabled"
				if oldState == "deleted" {
					retired.Operation = deleteCredential
				}
				change := changes()
				change.disposition = &retired
				if err := en.commitLocked(change); err != nil {
					t.Fatal(err)
				}
				keys := configList(f.groups["codex"][0]["keys"])
				delete(keys[0], "excluded-models")
				f.answer = "4"
				before := f.calls
				en.Tick(en.rules[rule.ID].NextRun)
				currentRuns := make(map[string]*Run)
				for task := en.nextRunnableLocked(); task != nil; task = en.nextRunnableLocked() {
					en.executeTask(task)
					currentRuns[task.frozen.AuthID] = en.runs[task.id]
				}
				wantCalls := 1
				if scope == scopeAllCredentials {
					wantCalls = 2
					sibling := currentRuns[f.codexSnapshot("single-key-two").AuthID]
					if sibling == nil || sibling.ActionStatus != "credential_kept_disabled" {
						t.Fatal("all-credentials detection did not preserve disabled sibling without restore permission", sibling)
					}
				}
				current := currentRuns[selected.AuthID]
				if current == nil || current.ActionStatus != "observe_only" || len(currentRuns) != wantCalls ||
					f.writes != wantWrites || f.calls != before+wantCalls || activeDisposition(en.managed[selected.AuthID]) ||
					f.codexSnapshot("single-key-two").Disabled != (scope != "single") {
					t.Fatal("route convergence affected another route or wrote provider state", currentRuns, f.writes, f.calls)
				}
			})
		}
	}
}

func TestProviderExplicitRecoveryUsesCurrentSnapshotWithoutActiveOwner(t *testing.T) {
	for _, history := range []string{"none", "ended"} {
		t.Run(history, func(t *testing.T) {
			f := newConfigAdapterFixture(t)
			keys := configList(f.groups["codex"][0]["keys"])
			keys[0]["excluded-models"] = []any{"legacy-*", "*"}
			en, _, _ := scopeFixture(t)
			en.host, en.rules = f.host, map[string]*Rule{}
			en.managed = make(map[string]*CredentialDisposition)
			selected := f.codexSnapshot("single-key-one")
			if !selected.Disabled || selected.ProviderExclusionSource != "explicit" {
				t.Fatal("fixture must expose a currently disabled route with key exclusions")
			}
			if history == "ended" {
				oldSnapshot := selected
				oldSnapshot.ProviderExclusionSource = "inherited"
				en.managed[selected.AuthID] = &CredentialDisposition{AuthID: selected.AuthID, State: "externally_enabled",
					RuleID: "old-rule", AnswerOwnerRuleID: "old-rule", Snapshot: oldSnapshot, Operation: disableCredential}
			}
			config := lifeConfig()
			config.AuthID, config.Provider, config.Models = "", "", []string{"alias"}
			rule, err := en.saveRule(context.Background(), Rule{Name: "explicit-current-recovery", Enabled: true,
				RunConfig: config, TargetScope: scopeAllCredentials, ObjectTypes: []string{objectProvider},
				Action: disableCredential, AutoRestore: true, Cron: "*/5 * * * *"}, false, "start")
			if err != nil {
				t.Fatal(err)
			}
			en.Tick(en.rules[rule.ID].NextRun)
			var restored *Run
			for task := en.nextRunnableLocked(); task != nil; task = en.nextRunnableLocked() {
				en.executeTask(task)
				if task.frozen.AuthID == selected.AuthID {
					restored = en.runs[task.id]
				}
			}
			current := en.managed[selected.AuthID]
			currentSnapshot := f.codexSnapshot("single-key-one")
			keys = configList(f.groups["codex"][0]["keys"])
			if restored == nil || restored.ActionStatus != "credential_restored" || f.writes != 1 || f.calls != 2 ||
				currentSnapshot.Disabled || currentSnapshot.ProviderExclusionSource != "explicit" || current == nil || current.State != "restored" ||
				current.AnswerOwnerRuleID != "" || len(configStrings(keys[1]["excluded-models"])) != 1 ||
				!contains(configStrings(keys[1]["excluded-models"]), "other-*") ||
				!contains(configStrings(f.groups["codex"][0]["excluded-models"]), "legacy-*") {
				t.Fatal("explicit recovery lost current exclusions or inherited an ended owner", restored, current, f.writes, f.calls)
			}
		})
	}
}

type slowDecisionSnapshotHost struct {
	*NativeHost
	entered chan struct{}
	resume  chan struct{}
}

func (h *slowDecisionSnapshotHost) CredentialSnapshot(ctx context.Context, id, index string) (CredentialSnapshot, error) {
	close(h.entered)
	select {
	case <-ctx.Done():
		return CredentialSnapshot{}, ctx.Err()
	case <-h.resume:
		return h.NativeHost.CredentialSnapshot(ctx, id, index)
	}
}

func TestSlowFinalSnapshotDoesNotBlockRuleDeletionOrRestoreItsEvidence(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, false, false)
	rows, err := f.round(t, rule)
	if err != nil || len(rows) != 1 || len(f.patches) != 0 {
		t.Fatal(rows, err)
	}
	run := f.engine.runs[rows[0].ID]
	for i := range run.Samples {
		run.Samples[i].QualityVerdict = "incorrect"
	}
	host := &slowDecisionSnapshotHost{NativeHost: f.host, entered: make(chan struct{}), resume: make(chan struct{})}
	f.engine.host = host
	decisionDone := make(chan struct{})
	go func() {
		f.engine.mu.Lock()
		f.engine.decideLocked(run)
		f.engine.mu.Unlock()
		close(decisionDone)
	}()
	select {
	case <-host.entered:
	case <-decisionDone:
		t.Fatalf("decision did not reach the final snapshot: %s", f.engine.runs[run.ID].ActionStatus)
	case <-time.After(3 * time.Second):
		close(host.resume)
		<-decisionDone
		t.Fatal("decision did not reach the final snapshot")
	}
	accepted := make(chan error, 1)
	go func() {
		_, err := f.engine.acceptRuleDelete(context.Background(), "slow-snapshot-delete", rule.ID, rule.Revision)
		accepted <- err
	}()
	select {
	case err := <-accepted:
		if err != nil {
			close(host.resume)
			<-decisionDone
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		close(host.resume)
		<-decisionDone
		t.Fatal("a slow final snapshot held the engine lock across deletion admission")
	}
	close(host.resume)
	<-decisionDone
	awaitRuleDeletion(t, f.engine, "slow-snapshot-delete")
	if len(f.patches) != 0 || f.engine.rules[rule.ID] != nil || f.engine.runs[run.ID] != nil || f.engine.managed["one"] != nil {
		t.Fatal("late snapshot restored deleted rule state or issued a credential write")
	}
}
