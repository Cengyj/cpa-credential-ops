package quality

import (
	"context"
	"errors"
	"math"
	"os"
	"testing"
	"testing/synctest"
	"time"
)

func TestManualRoundContinuesWhenAccountingCountersSaturate(t *testing.T) {
	en, host := lifeFixture(t)
	day := en.now().UTC().Format("2006-01-02")
	en.budget = Budget{Day: day, Calls: math.MaxInt - 1, ReservedTokens: math.MaxInt64 - 1, KnownTokens: math.MaxInt64 - 1, UnknownUsage: math.MaxInt - 1}
	host.execute = func(_ context.Context, _ Execution) Sample {
		sample := Sample{ExecutionStatus: "completed", Output: "4"}
		if len(host.calls) == 1 {
			sample.Usage = &Usage{Total: 2}
		}
		return sample
	}
	cfg := lifeConfig()
	cfg.Samples = 3
	run, err := en.Submit(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	en.executeTask(en.nextRunnableLocked())
	got, err := en.Run(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || len(host.calls) != cfg.Samples || len(got.Samples) != cfg.Samples {
		t.Fatalf("manual round: status=%s error=%s calls=%d samples=%d", got.Status, got.Error, len(host.calls), len(got.Samples))
	}
	want := Budget{Day: day, Calls: math.MaxInt, ReservedTokens: math.MaxInt64, KnownTokens: math.MaxInt64, UnknownUsage: math.MaxInt}
	for _, key := range []string{"budget", "budget:" + day} {
		var saved Budget
		if err := en.store.Get("meta", key, &saved); err != nil || saved != want || en.budget != saved {
			t.Fatalf("durable %s = %+v, memory = %+v, want %+v, err=%v", key, saved, en.budget, want, err)
		}
	}
}

func TestHistoricalQuotasDoNotStopManualCallsAcrossRestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.DataDir = t.TempDir()
		store, err := OpenStore(cfg.DataDir, cfg.MaxStorageBytes)
		if err != nil {
			t.Fatal(err)
		}
		budget := Budget{Day: time.Now().UTC().Format("2006-01-02"), Calls: 200, ReservedTokens: 1_280_000, KnownTokens: 1_400_000}
		legacy := legacySettingsFixture(t, cfg, 200, 32, 64)
		for key, value := range map[string]any{"settings": legacy, "quality_host_input": legacy, "budget": budget, "budget:" + budget.Day: budget} {
			if err := store.Put("meta", key, value); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		host := &lifecycleHost{target: Target{AuthID: "auth-a", AuthIndex: "fixture", Provider: "offline", Models: []string{"a"}, EffectiveAvailable: true}}
		for attempt := 1; attempt <= 2; attempt++ {
			func() {
				en, err := New(cfg, host)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := en.Close(); err != nil {
						t.Error(err)
					}
				}()
				run, err := en.Submit(t.Context(), lifeConfig())
				if err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				result, err := en.Run(run.ID)
				if err != nil {
					t.Fatal(err)
				}
				if result.Status != "completed" || len(result.Samples) != 1 || len(host.calls) != attempt {
					t.Fatalf("call %d: status=%s error=%s samples=%d calls=%d", budget.Calls+attempt, result.Status, result.Error, len(result.Samples), len(host.calls))
				}
				want := budget
				want.Calls += attempt
				want.ReservedTokens += int64(attempt * lifeConfig().Parameters.MaxTokens)
				want.UnknownUsage += attempt
				var saved Budget
				if err := en.store.Get("meta", "budget:"+budget.Day, &saved); err != nil || saved != want || en.budget != saved {
					t.Fatalf("on restart %d: ledger=%+v memory=%+v want=%+v err=%v", attempt, saved, en.budget, want, err)
				}
			}()
		}
	})
}

func TestManualJudgeAndRuleShareUsageBeyondHistoricalQuota(t *testing.T) {
	en, base, _ := manualOnlyFixture(t)
	host := &recordingWorkflowHost{manualOnlyHost: base}
	en.host = host
	const initialCalls = 200
	seedWorkflowCallCount(t, en, initialCalls)
	cfg := lifeConfig()
	cfg.Judge = Judge{Mode: "llm", AuthID: "auth-c", Provider: "offline", Model: "a"}
	run, err := en.Submit(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	en.executeTask(en.nextRunnableLocked())
	result, err := en.Run(run.ID)
	if err != nil || result.Status != "completed" || len(result.Samples) != 1 || result.Samples[0].QualityVerdict != "correct" ||
		result.Samples[0].JudgeUsage == nil || result.Samples[0].JudgeUsage.Total != 3 ||
		len(host.calls) != 2 || host.calls[0].Source != "manual_test" || !host.calls[1].Judge {
		t.Fatal("manual answer and independent judge did not both complete", result, host.calls, err)
	}
	rule, err := en.SaveRule(t.Context(), Rule{RunConfig: lifeConfig(), Enabled: true, Action: "observe_only"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ruleRun, err := en.RunRule(t.Context(), rule.ID)
	if err != nil {
		t.Fatal(err)
	}
	en.executeTask(en.nextRunnableLocked())
	result, err = en.Run(ruleRun.ID)
	if err != nil || result.Status != "completed" || len(result.Samples) != 1 || result.Samples[0].Output != "4" || len(host.calls) != 3 || host.calls[2].Source != "scheduled_probe" {
		t.Fatal("rule round did not finish in the same accounting day", result, host.calls, err)
	}
	checkWorkflowCallCount(t, en, initialCalls+3, initialCalls*64+2*cfg.Parameters.MaxTokens+512, initialCalls+7)
}

func TestBudgetLateUsageRemainsOnAdmissionDay(t *testing.T) {
	en, _ := lifeFixture(t)
	dayOne, err := en.reserve(64)
	if err != nil {
		t.Fatal(err)
	}
	en.now = func() time.Time { return time.Date(2026, 11, 14, 0, 0, 1, 0, time.UTC) }
	dayTwo, err := en.reserve(64)
	if err != nil {
		t.Fatal(err)
	}
	if err = en.account(dayOne, &Usage{Total: 2000}); err != nil {
		t.Fatal(err)
	}
	if err = en.account(dayTwo, &Usage{Total: 80}); err != nil {
		t.Fatal(err)
	}
	if en.budget.Day != dayTwo || en.budget.Calls != 1 || en.budget.KnownTokens != 80 || en.budget.ReservedTokens != 64 {
		t.Fatal("prior-day completion polluted the current-day budget", en.budget)
	}
	var prior Budget
	if err = en.store.Get("meta", "budget:"+dayOne, &prior); err != nil || prior.KnownTokens != 2000 || prior.Calls != 1 {
		t.Fatal("prior-day usage was discarded", prior, err)
	}
	if _, err = en.reserve(64); err != nil {
		t.Fatal("failed to record another current-day reservation", err)
	}
}

func TestBudgetLedgerRetentionProtectsUnfinishedCalls(t *testing.T) {
	en, _ := lifeFixture(t)
	en.cfg.RetentionDays = 1
	oldDay, err := en.reserve(64)
	if err != nil {
		t.Fatal(err)
	}
	en.now = func() time.Time { return time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC) }
	if _, err = en.reserve(64); err != nil {
		t.Fatal(err)
	}
	var retained Budget
	if err = en.store.Get("meta", "budget:"+oldDay, &retained); err != nil {
		t.Fatal("in-flight prior day was pruned", err)
	}
	if err = en.account(oldDay, nil); err != nil {
		t.Fatal(err)
	}
	if err = en.store.Get("meta", "budget:"+oldDay, &retained); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expired settled day was retained indefinitely", err)
	}
}

func TestLegacyLedgerAndClockRollbackPreserveEachDaysUsage(t *testing.T) {
	en, _ := lifeFixture(t)
	oldDay := en.now().Format("2006-01-02")
	en.budget = Budget{Day: oldDay, Calls: 1, KnownTokens: 2_000_123, ReservedTokens: 64}
	if err := en.store.Put("meta", "budget", en.budget); err != nil {
		t.Fatal(err)
	}
	en.now = func() time.Time { return time.Date(2026, 11, 14, 0, 0, 0, 0, time.UTC) }
	newDay, err := en.reserve(64)
	if err != nil {
		t.Fatal(err)
	}
	var previous Budget
	if err := en.store.Get("meta", "budget:"+oldDay, &previous); err != nil || previous.KnownTokens != 2_000_123 {
		t.Fatal("legacy active budget was not preserved on first rollover", previous, err)
	}
	en.now = func() time.Time { return time.Date(2026, 11, 13, 13, 0, 0, 0, time.UTC) }
	if day, err := en.reserve(64); err != nil || day != oldDay {
		t.Fatal("failed to record a reservation on the restored day", day, err)
	}
	want := Budget{Day: oldDay, Calls: 2, KnownTokens: 2_000_123, ReservedTokens: 128}
	if err := en.store.Get("meta", "budget:"+oldDay, &previous); err != nil || previous != want || en.budget != want {
		t.Fatal("rollback reset or misplaced prior usage", previous, en.budget, err)
	}
	var later Budget
	if err := en.store.Get("meta", "budget:"+newDay, &later); err != nil || later != (Budget{Day: newDay, Calls: 1, ReservedTokens: 64}) {
		t.Fatal("rollback overwrote the other day's ledger", later, err)
	}
}

func TestBudgetUsesUTCAndSaturatesUntrustedTokenTotals(t *testing.T) {
	en, _ := lifeFixture(t)
	en.now = func() time.Time {
		return time.Date(2026, 11, 14, 1, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	}
	day, err := en.reserve(64)
	if err != nil || day != "2026-11-13" {
		t.Fatal("budget date was not UTC", day, err)
	}
	if err = en.account(day, &Usage{Total: math.MaxInt64}); err != nil {
		t.Fatal(err)
	}
	if _, err = en.reserve(64); err != nil {
		t.Fatal("saturated usage stopped another call", err)
	}
	if err = en.account(day, &Usage{Total: 1}); err != nil {
		t.Fatal(err)
	}
	if en.budget != (Budget{Day: day, Calls: 2, ReservedTokens: 128, KnownTokens: math.MaxInt64}) || len(en.budgetPending) != 0 {
		t.Fatal("UTC ledger lost usage or wrapped the total", en.budget)
	}
}
