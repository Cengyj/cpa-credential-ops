package quality

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestConfirmProviderProbeStateAfterResponse(t *testing.T) {
	ctx := context.Background()
	f := newConfigAdapterFixture(t)
	r := f.selectedCodex("single-key-two")
	enabled, err := f.host.CredentialSnapshot(ctx, r.id, r.index)
	if err != nil {
		t.Fatal(err)
	}
	originalCall := f.host.Call
	key := configList(f.groups["codex"][0]["keys"])[1]
	for _, tc := range []struct {
		name                                           string
		disabled                                       bool
		registered                                     []string
		file                                           *pluginapi.HostAuthFileEntry
		runtimeUnavailable, omit, duplicate, swappedID bool
		wantUnknown                                    bool
	}{
		{name: "registered model names may change", registered: []string{"new-alias"}},
		{name: "a suspended runtime request leaves the route enabled", registered: []string{"alias"},
			file: &pluginapi.HostAuthFileEntry{Status: "error", Unavailable: true, NextRetryAfter: time.Now().Add(time.Hour)}},
		{name: "disabled wildcard route uses an empty registration", disabled: true, registered: []string{}, file: &pluginapi.HostAuthFileEntry{Status: "active"}},
		{name: "file credential collides with the route", registered: []string{"alias"}, file: &pluginapi.HostAuthFileEntry{Source: "file"}, wantUnknown: true},
		{name: "runtime is disabled while config is enabled", registered: []string{"alias"}, file: &pluginapi.HostAuthFileEntry{Disabled: true}, wantUnknown: true},
		{name: "enabled config has no registered models yet", registered: []string{}, wantUnknown: true},
		{name: "disabled config still has a registration", disabled: true, registered: []string{"alias"}, wantUnknown: true},
		{name: "model registration omitted from the callback", disabled: true, wantUnknown: true},
		{name: "runtime lookup failed", runtimeUnavailable: true, wantUnknown: true},
		{name: "route absent from runtime", omit: true, wantUnknown: true},
		{name: "ambiguous runtime identity", registered: []string{"alias"}, duplicate: true, wantUnknown: true},
		{name: "index now identifies a different runtime route", registered: []string{"alias"}, swappedID: true, wantUnknown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			expected := enabled
			expected.Disabled = tc.disabled
			patterns := []any{"other-*"}
			if tc.disabled {
				patterns = append(patterns, "*")
			}
			f.mu.Lock()
			key["excluded-models"] = patterns
			f.mu.Unlock()
			f.host.Call = func(method string, req, out any) error {
				switch method {
				case "host.auth.list":
					if tc.file == nil {
						return originalCall(method, req, out)
					}
					entry := *tc.file
					entry.ID, entry.AuthIndex, entry.Provider = r.id, r.index, r.executor
					out.(*struct {
						Files []pluginapi.HostAuthFileEntry `json:"files"`
					}).Files = []pluginapi.HostAuthFileEntry{entry}
				case "host.auth.models":
					if tc.runtimeUnavailable {
						return errors.New("offline runtime read failed")
					}
					current := pluginapi.HostAuthModels{ID: r.id, AuthIndex: r.index, Provider: r.executor, Models: tc.registered}
					if tc.swappedID {
						current.ID = "different-id"
					}
					items := []pluginapi.HostAuthModels{current}
					if tc.duplicate {
						items = append(items, current)
					}
					if tc.omit {
						items = []pluginapi.HostAuthModels{}
					}
					out.(*pluginapi.HostAuthModelsResponse).Credentials = items
				default:
					t.Fatalf("unexpected callback %s", method)
				}
				return nil
			}
			err := f.host.confirmProviderProbeState(ctx, expected)
			if (err != nil) != tc.wantUnknown || errors.Is(err, errProviderProbeStateChanged) {
				t.Fatalf("readback result = %v, want unconfirmed = %t", err, tc.wantUnknown)
			}
		})
	}
}
