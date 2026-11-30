package quality

import (
	"errors"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestFileProbeSnapshotFields(t *testing.T) {
	before := CredentialSnapshot{AuthID: "id", Name: "one.json", Provider: "codex", AuthIndex: "old", Fingerprint: "old", UpdatedAt: time.Now()}
	after := before
	after.Fingerprint, after.AccountFingerprint = "new", "new"
	after.UpdatedAt, after.FileModifiedAt = time.Time{}, time.Now()
	if !sameSnapshot(before, after) || sameRetainedSnapshot(before, after) {
		t.Fatal("unexpected treatment of a stable file with new runtime and content metadata")
	}
	for _, change := range []func(*CredentialSnapshot){
		func(s *CredentialSnapshot) { s.AuthID = "other" },
		func(s *CredentialSnapshot) { s.AuthIndex = "other" },
		func(s *CredentialSnapshot) { s.Name = "other.json" },
		func(s *CredentialSnapshot) { s.Provider = "openai" },
		func(s *CredentialSnapshot) { s.Disabled = true },
	} {
		next := after
		change(&next)
		if sameSnapshot(before, next) {
			t.Fatal("accepted change to a required file or status field")
		}
	}
	for _, clear := range []func(*CredentialSnapshot){
		func(s *CredentialSnapshot) { s.AuthID = "" },
		func(s *CredentialSnapshot) { s.AuthIndex = "" },
		func(s *CredentialSnapshot) { s.Name = "" },
		func(s *CredentialSnapshot) { s.Provider = "" },
	} {
		next := after
		clear(&next)
		if sameSnapshot(next, next) {
			t.Fatal("accepted empty required identity field")
		}
	}
}

func TestFileProbeRechecksPinnedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name, fault, wantError string
		changed                bool
	}{
		{name: "ordinary runtime and token updates"},
		{name: "state changed", fault: "disable", wantError: "credential changed during management probe", changed: true},
		{name: "reused index", fault: "reuse", wantError: "credential changed during management probe", changed: true},
		{name: "read failed", fault: "read", wantError: "could not read credential after management probe"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := managementTestFixture(t)
			ctx := t.Context()
			before, err := f.host.CredentialSnapshot(ctx, "one", "one")
			if err != nil {
				t.Fatal(err)
			}
			call := f.host.Call
			f.host.Call = func(method string, request, response any) error {
				f.mu.Lock()
				afterRequest := f.probes > 0
				if method == "host.auth.get_runtime" && afterRequest {
					entry := f.entries["one"]
					entry.Disabled = tc.fault == "disable"
					if tc.fault == "reuse" {
						entry.ID = "other"
					}
					entry.ModTime, entry.UpdatedAt = time.Now(), time.Time{}
					f.entries["one"] = entry
					f.changedContent = true
				}
				f.mu.Unlock()
				if method == "host.auth.get" && afterRequest && tc.fault == "read" {
					return errors.New("offline read failure")
				}
				return call(method, request, response)
			}
			sample := f.host.executeManaged(ctx, Execution{AuthID: before.AuthID, Provider: before.Provider, Model: "a", ManagedProbe: &before, Parameters: Parameters{MaxTokens: 64, ReasoningEffort: "high"}})
			if f.probes != 1 || f.disabledProbes != 0 || sample.Output != "4" || sample.Error != tc.wantError || sample.Evidence.ConditionsChanged != tc.changed ||
				(sample.ExecutionStatus == "completed") != (tc.wantError == "") {
				t.Fatalf("probe count=%d, wrong target count=%d, status=%q, output=%q, error=%q, changed=%v", f.probes, f.disabledProbes, sample.ExecutionStatus, sample.Output, sample.Error, sample.Evidence.ConditionsChanged)
			}
		})
	}
}

func TestFileCredentialWritesAcceptMetadataChanges(t *testing.T) {
	f := managementTestFixture(t)
	ctx := t.Context()
	before, err := f.host.CredentialSnapshot(ctx, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	live := f.entries["one"]
	live.ModTime, live.UpdatedAt = time.Now(), time.Time{}
	f.entries["one"] = live
	call := f.host.Call
	f.host.Call = func(method string, request, response any) error {
		f.mu.Lock()
		if method == "host.auth.get" && len(f.patches) == 1 {
			f.changedContent = true
		}
		f.mu.Unlock()
		return call(method, request, response)
	}
	after, err := f.host.SetCredentialDisabled(ctx, before, true)
	if err != nil || !after.Disabled || after.AuthIndex != "one" || len(f.patches) != 1 {
		t.Fatalf("disabled=%v, locator=%q, writes=%d, error=%v", after.Disabled, after.AuthIndex, len(f.patches), err)
	}
	if err = f.host.DeleteCredential(ctx, after); err != nil || f.deletes != 1 {
		t.Fatalf("deletes=%d error=%v", f.deletes, err)
	}
}

func TestFileDeletionCannotConfirmReusedIndex(t *testing.T) {
	f := managementTestFixture(t)
	ctx := t.Context()
	before, err := f.host.CredentialSnapshot(ctx, "one", "one")
	if err != nil {
		t.Fatal(err)
	}
	call := f.host.Call
	f.host.Call = func(method string, request, response any) error {
		f.mu.Lock()
		if method == "host.auth.list" && f.deletes == 1 {
			f.entries["one"] = pluginapi.HostAuthFileEntry{ID: "another", Name: "another.json", AuthIndex: before.AuthIndex}
		}
		f.mu.Unlock()
		return call(method, request, response)
	}
	err = f.host.DeleteCredential(ctx, before)
	if err == nil || errors.Is(err, errCredentialPrecondition) || f.deletes != 1 {
		t.Fatalf("post-write reuse: deletes=%d err=%v", f.deletes, err)
	}
}

func TestFileProbesAndWritesRequirePinnedIndex(t *testing.T) {
	for _, status := range []string{"moved", "reused", "empty"} {
		t.Run(status, func(t *testing.T) {
			f := managementTestFixture(t)
			ctx := t.Context()
			before, err := f.host.CredentialSnapshot(ctx, "one", "one")
			if err != nil {
				t.Fatal(err)
			}
			live := f.entries["one"]
			live.AuthIndex = "new-index"
			f.entries[live.AuthIndex] = live
			delete(f.entries, "one")
			if status == "reused" {
				f.entries["one"] = pluginapi.HostAuthFileEntry{ID: "another", AuthIndex: "one", Name: "another.json", Provider: "codex"}
			}
			if status == "empty" {
				before.AuthIndex = ""
			}
			s := f.host.executeManaged(ctx, Execution{AuthID: before.AuthID, Provider: before.Provider, Model: "a", ManagedProbe: &before, Parameters: Parameters{MaxTokens: 64, ReasoningEffort: "high"}})
			if s.ExecutionStatus != "failed" || f.probes != 0 {
				t.Fatalf("probe count=%d status=%q", f.probes, s.ExecutionStatus)
			}
			if _, err = f.host.SetCredentialDisabled(ctx, before, true); !errors.Is(err, errCredentialPrecondition) || len(f.patches) != 0 {
				t.Fatalf("patches=%d error=%v", len(f.patches), err)
			}
			if err = f.host.DeleteCredential(ctx, before); !errors.Is(err, errCredentialPrecondition) || f.deletes != 0 {
				t.Fatalf("deletes=%d error=%v", f.deletes, err)
			}
		})
	}
}
