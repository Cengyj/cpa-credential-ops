package quality

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// A browser can read its entry page before the first backend verification
// finishes. Freeze time so the cache cannot pass these tests by aging out.
func TestDisplayDirectoryFollowsManagementConnection(t *testing.T) {
	f := newConfigAdapterFixture(t)
	m := f.host.Management
	now := time.Now()
	en := &Engine{host: f.host, now: func() time.Time { return now }}
	set := func(state string, revision uint64) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.status = ConnectionStatus{State: state, Revision: revision}
		m.key = ""
		if state == "ready" {
			m.key = "offline-panel"
		}
	}
	read := func(verified bool) *directorySnapshot {
		t.Helper()
		s, err := en.directorySnapshot(t.Context(), "", false)
		if err != nil || s.providers.Verified != verified {
			t.Fatal("directory used an obsolete provider verification state", err)
		}
		available := 0
		for _, row := range s.items {
			if row.IsProvider && row.EffectiveAvailable {
				available++
			}
		}
		if (available > 0) != verified {
			t.Fatal("availability did not follow current management access")
		}
		again, err := en.directorySnapshot(t.Context(), "", false)
		if err != nil || again != s {
			t.Fatal("unchanged connection did not retain display caching")
		}
		return s
	}
	set("unconfigured", 1)
	previous := read(false)
	for _, step := range []struct {
		state    string
		revision uint64
	}{
		{"ready", 2}, {"ready", 3}, {"restricted", 3}, {"ready", 3}, {"unconfigured", 4},
	} {
		set(step.state, step.revision)
		if _, err := en.directorySnapshot(t.Context(), previous.id, false); !errors.Is(err, errDirectoryExpired) {
			t.Fatal("stale continuation worked before the new first page was requested")
		}
		current := read(step.state == "ready")
		if current == previous {
			t.Fatal("a different management revision reused the old directory")
		}
		if _, err := en.directorySnapshot(t.Context(), previous.id, false); err == nil || !strings.Contains(err.Error(), "snapshot_expired") {
			t.Fatal("continuation crossed an authorization boundary")
		}
		previous = current
	}
	if f.writes != 0 || f.calls != 0 || f.attempts != 0 {
		t.Fatal("a display read performed a mutation or probe")
	}
}

func TestDisplayDirectoryRejectsManagementBasisAcrossIdenticalCatalogs(t *testing.T) {
	f := newConfigAdapterFixture(t)
	now := time.Now()
	en := &Engine{host: f.host, now: func() time.Time { return now }}
	items := make([]Target, 101)
	for i := range items {
		items[i].AuthID = strconv.Itoa(1000 + i)
	}
	snapshot := func() *directorySnapshot {
		return &directorySnapshot{id: ID(), created: now, connection: en.directoryConnection(), items: items}
	}
	old := snapshot()
	en.directory.recent = []*directorySnapshot{old}
	req := pluginapi.ManagementRequest{Query: url.Values{
		"limit": {"100"}, "offset": {"0"}, "view": {directoryFormat},
		"fresh": {"1"}, "basis": {old.id}, "ordinal": {"100"},
	}}
	if rows := en.projectedDirectory(t.Context(), req, snapshot()); rows["same_as"] != old.id {
		t.Fatal("an unchanged basis was not reused within the same connection")
	}
	m := f.host.Management
	m.mu.Lock()
	m.status.Revision++
	m.mu.Unlock()
	rows := en.projectedDirectory(t.Context(), req, snapshot())
	if rows["same_as"] != nil || rows["catalog"] == nil {
		t.Fatal("a new authority must supply the whole catalog even if its bytes match")
	}
}

func TestDisplayDirectoryRejectsManagementRotationDuringScan(t *testing.T) {
	for _, continuous := range []bool{false, true} {
		f := newConfigAdapterFixture(t)
		en := &Engine{host: f.host, now: time.Now}
		original, reads := f.host.Call, 0
		f.host.Call = func(method string, req, res any) error {
			if method == "host.auth.list" {
				reads++
				if reads == 1 || continuous {
					m := f.host.Management
					m.mu.Lock()
					m.status.Revision++
					m.mu.Unlock()
				}
			}
			return original(method, req, res)
		}
		s, err := en.directorySnapshot(t.Context(), "", false)
		if reads != 2 {
			t.Fatal("a changed authority must trigger exactly one replacement scan", reads)
		}
		if continuous {
			if err == nil || s != nil || len(en.directory.recent) != 0 {
				t.Fatal("a continuously changing scan was published")
			}
		} else if err != nil || !s.providers.Verified || len(en.directory.recent) != 1 {
			t.Fatal("a stable replacement scan did not become available", err)
		}
	}
}
