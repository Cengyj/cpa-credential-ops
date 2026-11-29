package login

import (
	"context"
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cliproxyapi-plugins/model-quality/login/conversion"
	codex "github.com/cliproxyapi-plugins/model-quality/login/oauth"
	"github.com/cliproxyapi-plugins/model-quality/quality"
)

// This offline host exposes only the account fixture's known file entries.
// The tests perform no model executions or credential disposition operations.
type accountRuleHost struct {
	quality.Host
	accounts *fakeHost
}

func (h accountRuleHost) Targets(context.Context) ([]quality.Target, error) {
	h.accounts.mu.Lock()
	defer h.accounts.mu.Unlock()
	var items []quality.Target
	for _, entry := range h.accounts.entries {
		items = append(items, quality.Target{AuthID: entry.ID, AuthIndex: entry.Index, Provider: entry.Provider, ObjectType: "oauth",
			RuntimeStatus: entry.Status, ManualDisabled: entry.Disabled, EffectiveAvailable: !entry.Disabled,
			IdentityVersion: "offline", Models: []string{"fixture-model"}})
	}
	return items, nil
}

func TestRejectedConversionCannotFinishPriorQualityReservation(t *testing.T) {
	host := newFakeHost()
	cfg := quality.DefaultConfig()
	cfg.DataDir = filepath.Join(t.TempDir(), "quality")
	open := func() *quality.Engine {
		en, err := quality.New(cfg, accountRuleHost{accounts: host})
		if err != nil {
			t.Fatal(err)
		}
		return en
	}
	source := conversionFixture(t)
	converted, err := conversion.Convert([]byte(source), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	item := converted.Items[0]
	prepare := quality.CredentialLoginPrepareRequest{AuthID: item.Filename, PreparationID: "conversion:" + conversion.Identity(item)}
	en := open()
	if _, err := en.PrepareCredentialLogin(t.Context(), prepare); err != nil {
		t.Fatal(err)
	}
	if err := en.Close(); err != nil {
		t.Fatal(err)
	}
	en = open()
	t.Cleanup(func() { _ = en.Close() })
	opts := offlineOptions(t)
	opts.Call = host.call
	opts.Prepare = func(ctx context.Context, id, identity, key string) error {
		_, err := en.PrepareCredentialLogin(ctx, quality.CredentialLoginPrepareRequest{AuthID: id, ExpectedIdentity: identity, PreparationID: key})
		return err
	}
	opts.FinishWrite = en.FinishCredentialLogin
	s := offlineService(t, opts)
	// A different batch arrives before the first read-only receipt reconciliation.
	response := conversionRequest(t, s, "upload", "another-conversion-batch", source)
	if response.StatusCode != 200 || host.saves != 0 {
		t.Fatalf("rejected attempt unexpectedly performed a save: http=%d saves=%d", response.StatusCode, host.saves)
	}
	if pending := en.PendingCredentialLogins(); pending[prepare.AuthID] != prepare.PreparationID {
		t.Fatal("rejected attempt consumed the restart reservation before its receipt could be checked")
	}
	s.opts.PendingWrites = en.PendingCredentialLogins
	s.reconcileCredentialReceipts()
	prepare.PreparationID = "fresh-credential-write"
	if _, err := en.PrepareCredentialLogin(t.Context(), prepare); err == nil || host.saves != 0 {
		t.Fatal("missing original receipt admitted another credential write")
	}
}

func TestUnknownWriteRetainsPrincipalAcrossNewLoginAndLocator(t *testing.T) {
	for _, original := range []string{"account", "conversion"} {
		t.Run(original, func(t *testing.T) {
			host := newFakeHost()
			cfg := quality.DefaultConfig()
			cfg.DataDir = filepath.Join(t.TempDir(), "quality")
			engine, err := quality.New(cfg, accountRuleHost{accounts: host})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = engine.Close() })
			opts := offlineOptions(t)
			var writes atomic.Int32
			opts.Call = func(method string, in, out any) error {
				if method == "host.auth.save" && writes.Add(1) == 1 {
					return errors.New("fixture lost the save response before the file was visible")
				}
				return host.call(method, in, out)
			}
			var unrelated atomic.Bool
			opts.Exchange = func(context.Context, string, *codex.PKCECodes, string) (*codex.CodexAuthBundle, error) {
				workspace := "offline-account"
				if unrelated.Load() {
					workspace = "unrelated-workspace"
				}
				return offlineBundle(t, time.Now(), workspace), nil
			}
			opts.Prepare = func(ctx context.Context, id, identity, key string) error {
				_, err := engine.PrepareCredentialLogin(ctx, quality.CredentialLoginPrepareRequest{AuthID: id, ExpectedIdentity: identity, PreparationID: key})
				return err
			}
			opts.FinishWrite = engine.FinishCredentialLogin
			service := offlineService(t, opts)
			if original == "account" {
				first := startOfflineAccount(t, service, importOfflineAccount(t, service), "", "commit_unknown")
				if first.TargetAuthID == "" {
					t.Fatal("expected a locator on the unresolved receipt")
				}
			} else {
				result := conversionRequest(t, service, "upload", "unknown-conversion", conversionFixture(t))
				if result.StatusCode != 200 {
					t.Fatal("conversion was not accepted", result.StatusCode)
				}
			}
			if err := service.Close(); err != nil {
				t.Fatal(err)
			}
			service = offlineService(t, opts)
			// The generic login uses another job and a newly generated filename.
			next := startCandidate(t, service, offlineStart())
			if _, err := service.Commit(t.Context(), next.ID, next.CandidateID, next.Revision); SafeCode(err) != "login_commit_pending" || writes.Load() != 1 {
				t.Fatalf("unresolved principal did not block the new save: error=%v calls=%d", err, writes.Load())
			}
			if _, err := service.Cancel(next.ID, true); err != nil {
				t.Fatal(err)
			}
			// A different workspace for the same email does not own the first write.
			unrelated.Store(true)
			other := commitCandidate(t, service, startCandidate(t, service, offlineStart()))
			if other.Status != "committed" || writes.Load() != 2 {
				t.Fatal("unrelated verified principal inherited the first write's hold")
			}
		})
	}
}

func TestConcurrentCredentialCandidatesReserveOnePrincipal(t *testing.T) {
	host := newFakeHost()
	opts := offlineOptions(t)
	opts.Call = host.call
	entered := make(chan struct{}, 1)
	paused, release := context.WithCancel(t.Context())
	defer release()
	opts.Prepare = func(ctx context.Context, _, _, _ string) error {
		entered <- struct{}{}
		select {
		case <-paused.Done():
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	s := offlineService(t, opts)
	a := startCandidate(t, s, offlineStart())
	b := waitLogin(t, s, startSecurityBrowserFixture(t, s).ID, "awaiting_commit")
	if _, err := s.Commit(t.Context(), a.ID, a.CandidateID, a.Revision); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("first candidate did not acquire its preparation")
	}
	if _, err := s.Commit(t.Context(), b.ID, b.CandidateID, b.Revision); SafeCode(err) != "login_commit_pending" {
		t.Fatalf("another candidate reserved the same verified principal: %v", err)
	}
	release()
	waitLogin(t, s, a.ID, "committed")
	if host.saves != 1 {
		t.Fatal("concurrent submissions did not produce exactly one SDK save")
	}
}

func TestPendingCredentialWriteRequiresRecordedPrincipal(t *testing.T) {
	legacy := storedJob{View: Job{Status: "commit_unknown", TargetAuthID: "old-file"}, RateKey: "email-evidence"}
	if legacy.pendingWriteForPrincipal("email-evidence") || legacy.pendingWriteForPrincipal("old-file") {
		t.Fatal("missing legacy principal was inferred from an email or filename")
	}
	legacy.AdoptedPrincipal = "confirmed-principal"
	if !legacy.pendingWriteForPrincipal("confirmed-principal") || legacy.pendingWriteForPrincipal("other-principal") {
		t.Fatal("verified legacy receipt ownership was lost")
	}
	legacy.View.Status = "committed"
	if legacy.pendingWriteForPrincipal("confirmed-principal") {
		t.Fatal("an already settled write reserved its principal")
	}
}

func TestAccountReauthorizationCoordinatesCurrentRules(t *testing.T) {
	for _, mode := range []string{"manual", "automatic", "restart_after_receipt"} {
		t.Run(mode, func(t *testing.T) {
			host := newFakeHost()
			cfg := quality.DefaultConfig()
			cfg.DataDir = filepath.Join(t.TempDir(), "quality")
			open := func() *quality.Engine {
				en, err := quality.New(cfg, accountRuleHost{accounts: host})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = en.Close() })
				return en
			}
			engine := open()
			opts := offlineOptions(t)
			opts.Call = host.call
			var prepared, finished atomic.Int32
			var armed atomic.Bool
			configure := func(en *quality.Engine) {
				opts.PendingWrites = en.PendingCredentialLogins
				opts.Prepare = func(ctx context.Context, id, identity, preparation string) error {
					_, err := en.PrepareCredentialLogin(ctx, quality.CredentialLoginPrepareRequest{
						AuthID: id, ExpectedIdentity: identity, PreparationID: preparation,
					})
					if err == nil && armed.Load() && identity != "" {
						rules := en.Rules()
						if len(rules) != 1 || !rules[0].Enabled || rules[0].Status != "credential_update_pending" {
							return errors.New("fixture failed to isolate active rule")
						}
						prepared.Add(1)
					}
					return err
				}
				opts.FinishWrite = func(id, preparation, identity, state string) error {
					if mode == "restart_after_receipt" && prepared.Load() == 1 && armed.Load() {
						return errors.New("offline crash between stores")
					}
					if state == "committed" && prepared.Load() > 0 {
						finished.Add(1)
					}
					return en.FinishCredentialLogin(id, preparation, identity, state)
				}
			}
			configure(engine)
			service := offlineService(t, opts)
			a := importOfflineAccount(t, service)
			original := startOfflineAccount(t, service, a, "", "committed")
			_, err := engine.SaveRule(t.Context(), quality.Rule{
				RunConfig: quality.RunConfig{AuthID: original.TargetAuthID, Provider: "codex", Models: []string{"fixture-model"}, QuestionID: "logic-boxes"},
				Name:      "bound account", Action: "observe_only", Enabled: true,
			}, false)
			if err != nil {
				t.Fatal(err)
			}
			items, err := service.Accounts()
			if err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			if mode == "automatic" {
				if _, err = service.UpdateAccount(AccountUpdate{ID: a.ID, Revision: items[0].Revision, AutoRelogin: true}); err != nil {
					t.Fatal(err)
				}
				settings, _ := service.AccountSettings()
				settings.InspectionEnabled, settings.AutoReloginEnabled = true, true
				if _, err = service.UpdateAccountSettings(settings); err != nil {
					t.Fatal(err)
				}
				host.mu.Lock()
				entry := host.entries[original.TargetAuthID]
				entry.Status, entry.StatusMessage = "error", "invalid_grant"
				host.entries[entry.ID] = entry
				host.mu.Unlock()
				service.accountMu.Lock()
				err = service.inspectAccountLocked(service.accounts[a.ID], true)
				service.accountMu.Unlock()
				if err != nil {
					t.Fatal(err)
				}
				items, _ = service.Accounts()
				result := waitLogin(t, service, items[0].LastJobID, "committed")
				if !result.Automatic || result.TargetAuthID != original.TargetAuthID {
					t.Fatal("automatic reauthorization lost the bound entry")
				}
			} else {
				result := startOfflineAccount(t, service, items[0], "", "committed")
				if result.TargetAuthID != original.TargetAuthID {
					t.Fatal("manual reauthorization changed the binding")
				}
			}
			if mode == "restart_after_receipt" {
				if engine.Rules()[0].Status != "credential_update_pending" || finished.Load() != 0 {
					t.Fatal("missing local acknowledgement was reported as resumed")
				}
				if err := service.Close(); err != nil {
					t.Fatal(err)
				}
				if err := engine.Close(); err != nil {
					t.Fatal(err)
				}
				engine = open()
				configure(engine)
				armed.Store(false)
				service = offlineService(t, opts)
				deadline := time.Now().Add(4 * time.Second)
				for time.Now().Before(deadline) && engine.Rules()[0].Status != "detecting" {
					time.Sleep(15 * time.Millisecond)
				}
				service.reconcileCredentialReceipts()
			}
			rules := engine.Rules()
			host.mu.Lock()
			saves := host.saves
			host.mu.Unlock()
			if prepared.Load() != 1 || finished.Load() != 1 || saves != 2 || len(rules) != 1 || !rules[0].Enabled || rules[0].Status != "detecting" || rules[0].SchedulingEnabled {
				t.Fatalf("prepared=%d completed=%d saves=%d rules=%+v", prepared.Load(), finished.Load(), saves, rules)
			}
			t.Logf("fresh authorizations=1 quality releases=1 total host saves=2 (initial + reauthorization)")
		})
	}
}

func TestAccountBindingRechecksAfterTransientSDKRead(t *testing.T) {
	host := newFakeHost()
	opts := offlineOptions(t)
	var temporarilyUnavailable atomic.Bool
	var offset atomic.Int64
	var rejected atomic.Int32
	base := time.Now().UTC()
	opts.Now = func() time.Time { return base.Add(time.Duration(offset.Load())) }
	opts.Call = func(method string, in, out any) error {
		if temporarilyUnavailable.Load() && method == "host.auth.list" {
			rejected.Add(1)
			return errors.New("fixture SDK bootstrap delayed")
		}
		return host.call(method, in, out)
	}
	opts.FinishWrite = func(_, _, _, state string) error {
		temporarilyUnavailable.Store(state == "committed")
		return nil
	}
	service := offlineService(t, opts)
	a := importOfflineAccount(t, service)
	job := startOfflineAccount(t, service, a, "", "committed")
	for range 4 {
		if _, err := service.Accounts(); err != nil {
			t.Fatal(err)
		}
	}
	job, err := service.Detail(job.ID)
	if err != nil || job.CanDelete {
		t.Errorf("history offers to discard the pending account binding: can_delete=%t, err=%v", job.CanDelete, err)
	}
	if err := service.DeleteJob(job.ID, job.Revision); SafeCode(err) != "conflict" {
		t.Fatalf("pending account binding lost its history: %v", err)
	}
	// A host can stay offline beyond ordinary history retention. Reopen the
	// same journal after that deadline before making the SDK available again.
	if err := service.Close(); err != nil {
		t.Fatal(err)
	}
	offset.Store(int64(terminalRetention + time.Hour))
	temporarilyUnavailable.Store(false)
	service = offlineService(t, opts)
	if _, err := service.Detail(job.ID); err != nil {
		t.Fatal("retention discarded a binding that still needed its receipt", err)
	}
	items, err := service.Accounts()
	if err != nil || len(items) != 1 || items[0].AuthID != job.TargetAuthID || items[0].AttentionRequired || rejected.Load() != 1 {
		t.Fatalf("committed receipt never re-bound after transient read: accounts=%v rejected=%d err=%v", len(items), rejected.Load(), err)
	}
	if retained, err := service.Detail(job.ID); err != nil || !retained.CanDelete {
		t.Fatal("settled binding kept history deletion blocked", err)
	}
	if err := service.DeleteJob(job.ID, job.Revision); err != nil {
		t.Fatal(err)
	}
	items, err = service.Accounts()
	if err != nil || len(items) != 1 || items[0].AuthID != job.TargetAuthID {
		t.Fatal("history cleanup changed the reconciled account binding", err)
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.saves != 1 {
		t.Fatal("binding review repeated an SDK save")
	}
	t.Log("deletion blocked while the SDK directory was unavailable; the same-volume reopen beyond 30 days recovered the binding, then history deletion succeeded; total SDK saves=1")
}

func TestAcceptedCredentialWriteWithMissingReceiptRemainsUnknown(t *testing.T) {
	opts := offlineOptions(t)
	host := newFakeHost()
	opts.Call = host.call
	service := offlineService(t, opts)
	consumer := &Service{ctx: t.Context(), opts: Options{Manager: service.opts.Manager}}
	pending := map[string]string{"fixture.json": "accepted-before-restart"}
	consumer.opts.PendingWrites = func() map[string]string { return pending }
	var state string
	consumer.opts.FinishWrite = func(id, job, _ string, outcome string) error {
		if pending[id] != job {
			t.Fatal("recovered a different operation")
		}
		state = outcome
		delete(pending, id)
		return nil
	}
	consumer.reconcileCredentialReceipts()
	consumer.reconcileCredentialReceipts()
	if state != "commit_unknown" || host.saves != 0 {
		t.Fatal("accepted write with missing receipt was reclassified or replayed", state, host.saves)
	}
}
