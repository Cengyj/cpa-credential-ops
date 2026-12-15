package quality

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const directoryFreshness = 2 * time.Second
const directoryContinuationTTL = 2 * time.Minute
const maxDirectorySnapshots = 4

// Provider visibility and model hints depend on both the configured
// management revision and its health. Keep only these public scalars.
type directoryConnection struct {
	revision uint64
	state    string
	policy   uint64
}

func (en *Engine) directoryConnection() directoryConnection {
	if h, ok := en.host.(*NativeHost); ok && h.Management != nil {
		status := h.Management.snapshot()
		return directoryConnection{revision: status.Revision, state: status.State, policy: en.directory.policy.Load()}
	}
	return directoryConnection{policy: en.directory.policy.Load()}
}

// A display snapshot contains projected targets only. Admission and dispatch
// always ask the host for their own current inventory and execution evidence.
type directorySnapshot struct {
	revision    uint64
	connection  directoryConnection
	id          string
	created     time.Time
	items       []Target
	providers   providerInventoryStatus
	project     sync.Once
	catalog     *displayCatalog
	catalogWire []byte
}

type directoryRead struct {
	done     chan struct{}
	snapshot *directorySnapshot
	err      error
}

type directoryPages struct {
	policy   atomic.Uint64
	revision atomic.Uint64
	mu       sync.Mutex
	recent   []*directorySnapshot
	reading  *directoryRead
}

func (en *Engine) targetPage(ctx context.Context, req pluginapi.ManagementRequest) (map[string]any, error) {
	token, fresh := req.Query.Get("snapshot"), req.Query.Get("fresh") == "1"
	if token != "" && fresh {
		return nil, errors.New("invalid_request: fresh inventory must start without a snapshot")
	}
	s, err := en.directorySnapshot(ctx, token, fresh)
	if err != nil {
		return nil, err
	}
	rows := en.projectedDirectory(ctx, req, s)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rows["snapshot"] = s.id
	rows["manual_binding_version"] = 1
	rows["capabilities"] = en.Capabilities()
	rows["provider_directory_verified"] = s.providers.Verified
	if s.providers.Reason != "" {
		rows["provider_directory_reason"] = s.providers.Reason
	}
	if s.connection != en.directoryConnection() || fresh && s.revision != en.directory.revision.Load() {
		return nil, errDirectoryExpired
	}
	return rows, nil
}

var errDirectoryExpired = errors.New("snapshot_expired: 目录快照已过期，请从第一页重新读取。")

func (en *Engine) directorySnapshot(ctx context.Context, token string, fresh bool) (*directorySnapshot, error) {
	cache := &en.directory
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		connection := en.directoryConnection()
		cache.mu.Lock()
		now := en.now()
		revision := cache.revision.Load()
		for _, s := range cache.recent {
			if s.connection != connection {
				continue
			}
			if token != "" && s.id == token && now.Before(s.created.Add(directoryContinuationTTL)) ||
				token == "" && !fresh && s.revision == revision && now.Before(s.created.Add(directoryFreshness)) {
				cache.mu.Unlock()
				return s, nil
			}
		}
		if token != "" {
			cache.mu.Unlock()
			return nil, errDirectoryExpired
		}
		if flight := cache.reading; flight != nil {
			cache.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-flight.done:
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				// Preflight waits for the earlier scan to finish, but must
				// obtain independent evidence observed after its own request.
				if fresh {
					continue
				}
				s := flight.snapshot
				if errors.Is(flight.err, context.Canceled) || s != nil && (s.revision != cache.revision.Load() || s.connection != en.directoryConnection()) {
					continue
				}
				return flight.snapshot, flight.err
			}
		}
		flight := &directoryRead{done: make(chan struct{})}
		cache.reading = flight
		cache.mu.Unlock()
		return en.refreshDirectory(ctx, flight)
	}
}

func (en *Engine) refreshDirectory(ctx context.Context, flight *directoryRead) (*directorySnapshot, error) {
	cache := &en.directory
	for attempt := 1; ; attempt++ {
		s, err := en.readDisplayDirectory(ctx)
		connection := en.directoryConnection()
		cache.mu.Lock()
		if err == nil && (s.revision != cache.revision.Load() || s.connection != connection) {
			// Keep all readers on one flight while replacing an invalidated scan.
			// Continuous changes must not keep a host request scanning indefinitely.
			if attempt == 1 {
				cache.mu.Unlock()
				continue
			}
			err = errors.New("unavailable: 读取期间目标目录持续变化，请稍后重试。")
		}
		if err == nil {
			s.id, s.created = ID(), en.now()
			flight.snapshot = s
			recent := []*directorySnapshot{s}
			for _, old := range cache.recent {
				if old.connection == s.connection && len(recent) < maxDirectorySnapshots && s.created.Before(old.created.Add(directoryContinuationTTL)) {
					recent = append(recent, old)
				}
			}
			cache.recent = recent
		}
		flight.err = err
		cache.reading = nil
		close(flight.done)
		cache.mu.Unlock()
		return flight.snapshot, err
	}
}

func (en *Engine) readDisplayDirectory(ctx context.Context) (*directorySnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := &directorySnapshot{
		revision:   en.directory.revision.Load(),
		connection: en.directoryConnection(),
		providers:  providerInventoryStatus{Verified: true},
	}
	items, err := en.visibleTargets(context.WithValue(ctx, providerInventoryStatusKey{}, &s.providers))
	if err != nil {
		return nil, err
	}
	// The manual model hints share one inventory scan. Only submission and
	// execution perform a strict read of the selected file or configured route.
	if h, ok := en.host.(manualProbeHost); ok && en.Capabilities().ManagementSession {
		h.manualProbeDirectoryTargets(ctx, items)
	}
	for i := range items {
		t := &items[i]
		en.describeManualProbe(t)
		t.Models, t.Reasons = slices.Clone(t.Models), slices.Clone(t.Reasons)
		t.ManualProbeModels = slices.Clone(t.ManualProbeModels)
		t.ErrorPolicyBlock = cloneValue(t.ErrorPolicyBlock)
		if reasoning, ok := t.Reasoning.(map[string]*thinkingOptions); ok {
			frozen := maps.Clone(reasoning)
			for name, options := range reasoning {
				if options == nil {
					continue
				}
				entry := *options
				entry.Levels = slices.Clone(options.Levels)
				entry.Modes = slices.Clone(options.Modes)
				frozen[name] = &entry
			}
			t.Reasoning = frozen
		}
	}
	if h, ok := en.host.(*NativeHost); ok && h.Management != nil && h.Management.ready() {
		h.Management.addModelReasoning(ctx, items)
	}
	for i := range items {
		items[i].providerProbeModels, items[i].reasoningModelIDs = nil, nil
	}
	s.items = items
	return s, ctx.Err()
}
