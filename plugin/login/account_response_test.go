package login

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cengyj/cpa-credential-ops/plugin/login/account"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestConditionalAccountListAlwaysProjectsCurrentEvidence(t *testing.T) {
	const header = "X-Credential-Ops-Accounts"
	const file = "synthetic-route.json"
	const id = "synthetic-account"
	h := newFakeHost()
	bundle := offlineBundle(t, time.Unix(1900000000, 0).UTC(), id).TokenData
	h.entries[file] = account.Entry{Index: file, ID: file, Name: file, Provider: "codex", Status: "active"}
	h.files[file] = map[string]any{"type": "codex", "email": "offline@example.test", "account_id": id, "id_token": bundle.IDToken, "access_token": bundle.AccessToken, "refresh_token": bundle.RefreshToken, "plan_type": "plus"}
	var get, list atomic.Int64
	var broken atomic.Bool
	opts := offlineOptions(t)
	opts.Call = func(m string, in, out any) error {
		switch m {
		case "host.auth.list":
			list.Add(1)
		case "host.auth.get":
			get.Add(1)
			if broken.Load() {
				return errors.New("synthetic failure")
			}
		default:
			return errors.New("unexpected callback")
		}
		return h.call(m, in, out)
	}
	s := offlineService(t, opts)
	c := offlineStart().Credentials
	a := storedAccount{View: Account{ID: id, Revision: 1, AuthID: file, HealthStatus: "healthy"}, Principal: (account.LoginPrincipal{AccountID: id, UserID: "offline-user"}).Key(), EmailHash: s.journal.fingerprint("account-email", c.Email), SecretRevision: 1, Credentials: c}
	put := func() { s.accountMu.Lock(); s.accounts[id] = a; s.accountMu.Unlock() }
	put()
	read := func(tag string) pluginapi.ManagementResponse {
		t.Helper()
		headers := make(http.Header)
		if tag != "" {
			headers.Set(header, tag)
		}
		l, g := list.Load(), get.Load()
		r := s.Handle(context.Background(), pluginapi.ManagementRequest{Method: "GET", Path: RoutePrefix + "/accounts", Headers: headers})
		if r.StatusCode != 200 || r.Headers.Get("Cache-Control") != "no-store" || list.Load() != l+1 || get.Load() != g+1 || h.saves != 0 {
			t.Fatal("every account read must project exactly one fresh SDK binding", r.StatusCode, list.Load()-l, get.Load()-g)
		}
		if bytes.Contains(r.Body, []byte(c.Password)) || bytes.Contains(r.Body, []byte(c.TOTPSecret)) {
			t.Fatal("secret in list")
		}
		return r
	}
	legacy := read("")
	if legacy.Headers.Get(header) != "" || ojson.GetBytes(legacy.Body, "items.0.binding_read_error").Exists() {
		t.Fatal("legacy list")
	}
	first := read("accounts-v1")
	tag := first.Headers.Get(header)
	if !regexp.MustCompile("^accounts-v1=[a-f0-9]{64}$").MatchString(tag) {
		t.Fatal("missing opaque account list validator")
	}
	if !bytes.Equal(first.Body, legacy.Body) {
		t.Fatal("new full list changed the old response")
	}
	verify := func() {
		t.Helper()
		r := read(tag)
		obj := ojson.ParseBytes(r.Body)
		if r.Headers.Get(header) != tag || obj.Get("items").Exists() || obj.Get("same_as").String() != strings.TrimPrefix(tag, "accounts-v1=") || obj.Get("total").Int() != 1 || len(r.Body) > 128 {
			t.Fatal("invalid short reply")
		}
	}
	verify()
	changed := func(field string) {
		t.Helper()
		r := read(tag)
		if r.Headers.Get(header) == tag || !ojson.GetBytes(r.Body, "items.0.id").Exists() || ojson.GetBytes(r.Body, "same_as").Exists() {
			t.Fatal("projection change hidden", field)
		}
		if ojson.GetBytes(r.Body, "items.0.revision").Int() != 1 {
			t.Fatal("fixture revision changed")
		}
		tag = r.Headers.Get(header)
		verify()
	}
	h.mu.Lock()
	h.files[file]["plan_type"] = "enterprise"
	h.mu.Unlock()
	changed("host plan")
	h.mu.Lock()
	h.files[file]["proxy_url"] = "direct"
	h.mu.Unlock()
	changed("host proxy")
	broken.Store(true)
	changed("host read failure")
	broken.Store(false)
	changed("host read recovery")
	a.View.Label = "revised"
	put()
	changed("label")
	a.View.AutoRelogin = true
	put()
	changed("repair permission")
	a.View.HealthReason = "awaiting_inspection"
	put()
	changed("health")
	a.View.SecurityPending = true
	put()
	changed("security pending")
	a.View.PendingUploadJobID = "synthetic-pending"
	put()
	changed("pending upload")
	a.EmailHash = s.journal.fingerprint("account-email", "another@example.test")
	put()
	changed("binding conflict")
	if r := read("accounts-v1=" + strings.Repeat("0", 64)); !ojson.GetBytes(r.Body, "items.0.binding_read_error").Exists() {
		t.Fatal("unrelated validator accepted")
	}
	if r := read("future-v2"); !ojson.GetBytes(r.Body, "items").Exists() || r.Headers.Get(header) != "" {
		t.Fatal("unknown opt-in must not change legacy response")
	}
	for _, headers := range []http.Header{{header: {"accounts-v1=invalid"}}, {header: {"accounts-v1", tag}}} {
		r := s.Handle(context.Background(), pluginapi.ManagementRequest{Method: "GET", Path: RoutePrefix + "/accounts", Headers: headers})
		if r.StatusCode != 400 {
			t.Fatal("malformed account negotiation", r.StatusCode)
		}
	}
	if r := s.Handle(context.Background(), pluginapi.ManagementRequest{Method: "GET", Path: RoutePrefix + "/accounts", Query: url.Values{"basis": {"anything"}}}); r.StatusCode != 400 {
		t.Fatal("list query whitelist widened")
	}
	if r := s.Handle(context.Background(), pluginapi.ManagementRequest{Method: "GET", Path: RoutePrefix + "/jobs", Headers: http.Header{header: {tag}}}); r.Headers.Get(header) != "" || !ojson.GetBytes(r.Body, "items").Exists() {
		t.Fatal("other route changed")
	}
}

func TestEmptyAccountValidationDoesNotHideNewMembership(t *testing.T) {
	s := offlineService(t, offlineOptions(t))
	const header = "X-Credential-Ops-Accounts"
	r := pluginapi.ManagementRequest{Method: "GET", Path: RoutePrefix + "/accounts", Headers: http.Header{header: {"accounts-v1"}}}
	first := s.Handle(context.Background(), r)
	tag := first.Headers.Get(header)
	if tag == "" || !ojson.GetBytes(first.Body, "items").IsArray() {
		t.Fatal("empty projection missing")
	}
	r.Headers.Set(header, tag)
	again := s.Handle(context.Background(), r)
	if !ojson.GetBytes(again.Body, "same_as").Exists() || ojson.GetBytes(again.Body, "total").Int() != 0 {
		t.Fatal("empty short reply")
	}
	s.accountMu.Lock()
	s.accounts["synthetic"] = storedAccount{View: Account{ID: "synthetic", Revision: 1}, Credentials: offlineStart().Credentials, SecretRevision: 1}
	s.accountMu.Unlock()
	after := s.Handle(context.Background(), r)
	if after.Headers.Get(header) == tag || !ojson.GetBytes(after.Body, "items.0.id").Exists() {
		t.Fatal("new account hidden")
	}
}
