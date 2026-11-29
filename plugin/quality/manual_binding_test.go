package quality

import (
	"bytes"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestManualFileOriginsRequireOAuthAccountType(t *testing.T) {
	types := []struct {
		index, provider, accountType string
		oauth                        bool
	}{
		{"codex-account", "codex", "oauth", true},
		{"claude-account", "claude", "OAuth2", true},
		{"older-account", "codex", "", true},
		{"codex-key", "codex", "api_key", false},
		{"claude-key", "claude", "api_key", false},
		{"other", "codex", "unknown", false},
	}
	var files []pluginapi.HostAuthFileEntry
	for _, tc := range types {
		id := tc.index + ".json"
		files = append(files, pluginapi.HostAuthFileEntry{ID: id, Name: id, AuthIndex: tc.index, Type: tc.provider, Provider: tc.provider,
			Source: "file", Status: "active", AccountType: tc.accountType, UpdatedAt: time.Now()})
	}
	host := &NativeHost{Call: func(method string, in, out any) error {
		switch method {
		case "host.auth.list":
			b, err := json.Marshal(map[string]any{"files": files})
			if err != nil {
				return err
			}
			return json.Unmarshal(b, out)
		case "host.auth.models":
			index := in.(pluginapi.HostAuthModelsRequest).AuthIndex
			reply := out.(*pluginapi.HostAuthModelsResponse)
			for _, f := range files {
				if index == "" || index == f.AuthIndex {
					reply.Credentials = append(reply.Credentials, pluginapi.HostAuthModels{ID: f.ID, AuthIndex: f.AuthIndex, Provider: f.Provider, Models: []string{"m"}})
				}
			}
			return nil
		case "host.auth.get_runtime":
			index := in.(pluginapi.HostAuthGetRequest).AuthIndex
			for _, f := range files {
				if f.AuthIndex == index {
					out.(*pluginapi.HostAuthGetRuntimeResponse).Auth = f
					return nil
				}
			}
		default:
			t.Fatalf("file classification reached %s", method)
		}
		return errors.New("unknown fixture index")
	}}
	ctx := t.Context()
	en, _, _ := semanticsEngine(t)
	en.host = host
	targets, err := host.Targets(ctx)
	if err != nil || len(targets) != len(files) {
		t.Fatal("file inventory unavailable", err)
	}
	var queued *Run
	for i, tc := range types {
		f, target := files[i], targets[i]
		if target.AuthID != f.ID || target.EffectiveAvailable != tc.oauth || (objectType(target) == objectOAuth) != tc.oauth || target.IsProvider {
			t.Fatalf("incorrect file origin for %s", f.ID)
		}
		cfg := RunConfig{AuthID: f.ID, Provider: f.Provider, Models: []string{"m"}, QuestionID: "logic-candy"}
		for _, bound := range []bool{false, true} {
			if bound {
				cfg.ExpectedAuthIndex, cfg.ExpectedObjectType = f.AuthIndex, objectOAuth
			}
			run, err := en.Submit(ctx, cfg)
			if (err == nil) != tc.oauth {
				t.Fatalf("manual submission for %s (bound=%t): %v", f.ID, bound, err)
			}
			if i == 0 {
				queued = run
			}
		}
		if !tc.oauth {
			if _, err := host.CredentialSnapshot(ctx, f.ID, f.AuthIndex); err == nil {
				t.Fatalf("file management admitted %s", f.ID)
			}
		}
	}
	if len(en.queue) != 6 || len(en.runs) != 6 || queued == nil {
		t.Fatal("manual queue contains an unexpected file origin")
	}
	en.runs[queued.ID].Status = "running"
	if err := en.checkExecution(ctx, queued.ID, queued.Config); err != nil {
		t.Fatal("queued OAuth credential did not retain eligibility", err)
	}
	files[0].AccountType = "api_key"
	if _, err := en.evaluate(ctx, queued.ID, queued.Config, files[0].ID, files[0].Provider, "m", queued.Source); err == nil {
		t.Fatal("queued OAuth test accepted a file that changed to an API key")
	}
}

func TestManualRequestChecksSelectedIdentityBeforeQueueing(t *testing.T) {
	file := scopedTarget("same-entry", "a")
	route := policyProvider()
	route.AuthID, route.AuthIndex, route.Provider = file.AuthID, file.AuthIndex, file.Provider
	en, host, _ := scopeFixture(t, file)
	cfg := RunConfig{AuthID: file.AuthID, Provider: file.Provider, Models: []string{"a"}, QuestionID: "logic-candy",
		ExpectedObjectType: objectProvider, ExpectedAuthIndex: file.AuthIndex, IdempotencyKey: "manual-selection"}
	post := func(status int) []byte {
		t.Helper()
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		response := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodPost, Path: "/v0/management/plugins/credential-ops/runs", Body: raw})
		if response.StatusCode != status {
			t.Fatalf("wanted %d, got %d: %s", status, response.StatusCode, response.Body)
		}
		return response.Body
	}
	post(409)
	host.targets = []Target{route}
	cfg.ExpectedObjectType = objectOAuth
	post(409)
	host.targets = []Target{file}
	cfg.ExpectedAuthIndex = "old-index"
	post(409)
	if len(en.queue) != 0 || len(en.runs) != 0 || host.executeCalls != 0 {
		t.Fatal("mismatched selections must leave no queued work")
	}
	cfg.ExpectedAuthIndex = file.AuthIndex
	receipt := post(202)
	host.targets = []Target{route}
	if !bytes.Equal(receipt, post(202)) || len(en.queue) != 1 {
		t.Fatal("replaying a previously accepted request must return its original receipt")
	}
	cfg.ExpectedObjectType = objectProvider
	post(409)
	host.targets = []Target{file}
	cfg.ExpectedObjectType, cfg.ExpectedAuthIndex, cfg.IdempotencyKey = "", "", "older-manual-client"
	post(202)
}

func TestManualFileIsRecheckedBetweenAdmissionAndExecution(t *testing.T) {
	file := scopedTarget("same-entry", "a")
	route := policyProvider()
	route.AuthID, route.AuthIndex, route.Provider = file.AuthID, file.AuthIndex, file.Provider
	en, host, _ := scopeFixture(t, file)
	cfg := RunConfig{AuthID: file.AuthID, Provider: file.Provider, Models: []string{"a"}, QuestionID: "logic-candy"}
	run, err := en.Submit(t.Context(), cfg)
	if err != nil || run.Config.SubjectIndex != file.AuthIndex || run.Config.ExpectedObjectType != objectOAuth {
		t.Fatalf("manual run must freeze the observed file index: %v", err)
	}
	en.runs[run.ID].Status = "running"
	if err := en.checkExecution(t.Context(), run.ID, run.Config); err != nil {
		t.Fatalf("the original entry should remain eligible: %v", err)
	}
	changed := file
	changed.AuthIndex = "replacement"
	for _, current := range []Target{route, changed} {
		host.targets = []Target{current}
		_, err := en.evaluate(t.Context(), run.ID, run.Config, file.AuthID, file.Provider, "a", run.Source)
		if err == nil || host.executeCalls != 0 {
			t.Fatal("queued manual request reached a changed entry")
		}
	}
}
