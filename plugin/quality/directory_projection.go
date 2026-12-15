package quality

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

// A lossless display dictionary is opt-in. The ordinary page size and the
// snapshot continuation contract never change. Expensive or high-entropy
// inventories continue on the existing paginated path.
const (
	directoryFormat = "catalog-v1"
	catalogBytes    = 768 << 10
	catalogRows     = 8192
	catalogProfiles = 512
)

type catalogEntry struct {
	ID      string `json:"id"`
	Index   string `json:"i"`
	Version string `json:"v"`
	Email   string `json:"e"`
	Profile int    `json:"p"`
}

type displayCatalog struct {
	Entries  []catalogEntry `json:"entries"`
	Profiles []Target       `json:"profiles"`
}

func (s *directorySnapshot) displayCatalog() *displayCatalog {
	s.project.Do(func() {
		if len(s.items) <= 100 || len(s.items) > catalogRows {
			return
		}
		profiles := make(map[string]int)
		c := &displayCatalog{Entries: make([]catalogEntry, 0, len(s.items))}
		// Reuse one buffer for the complete public JSON comparison. The map
		// owns a copy only for a new profile, never a slice of the scratch buffer.
		var scratch bytes.Buffer
		encoder := json.NewEncoder(&scratch)
		var item Target
		var cost int
		for i := range s.items {
			item = s.items[i]
			// visibleTargets orders the complete inventory by the public ID.
			if strings.TrimSpace(item.AuthID) == "" || i > 0 && s.items[i-1].AuthID >= item.AuthID {
				return
			}
			entry := catalogEntry{ID: item.AuthID, Index: item.AuthIndex, Version: item.IdentityVersion, Email: item.Email}
			item.AuthID, item.AuthIndex, item.IdentityVersion, item.Email = "", "", "", ""
			scratch.Reset()
			if encoder.Encode(&item) != nil {
				return
			}
			raw := scratch.Bytes()
			id, found := profiles[string(raw)]
			if !found {
				if len(c.Profiles) >= catalogProfiles {
					return
				}
				id = len(c.Profiles)
				profiles[string(raw)] = id
				c.Profiles = append(c.Profiles, item)
				cost += len(raw)
			}
			cost += len(entry.ID) + len(entry.Index) + len(entry.Version) + len(entry.Email) + 32
			if cost > catalogBytes {
				return
			}
			entry.Profile = id
			c.Entries = append(c.Entries, entry)
		}
		wire, err := json.Marshal(c)
		if err != nil || len(wire) > catalogBytes {
			return
		}
		s.catalog, s.catalogWire = c, wire
	})
	return s.catalog
}

// Only compare already materialized, complete snapshots. A prior token can
// reduce transfer after a fresh host scan; it cannot skip or authorize it.
func (en *Engine) projectedDirectory(ctx context.Context, req pluginapi.ManagementRequest, s *directorySnapshot) map[string]any {
	q := req.Query
	if q.Get("view") != directoryFormat || q.Get("offset") != "0" || q.Get("snapshot") != "" || q.Get("limit") != "100" {
		return page(s.items, req)
	}
	catalog := s.displayCatalog()
	if catalog == nil {
		return page(s.items, req)
	}
	rows := map[string]any{"view": directoryFormat, "total": len(s.items), "offset": 0}
	basis := q.Get("basis")
	ordinal, err := strconv.Atoi(q.Get("ordinal"))
	if q.Get("fresh") == "1" && len(q["basis"]) == 1 && len(q["ordinal"]) == 1 && len(basis) == 32 && basis != s.id &&
		err == nil && strconv.Itoa(ordinal) == q.Get("ordinal") && ordinal >= 0 && ordinal < len(s.items) {
		old, lookupErr := en.directorySnapshot(ctx, basis, false)
		if lookupErr == nil && old.revision == s.revision && old.connection == s.connection &&
			old.providers == s.providers && old.displayCatalog() != nil &&
			bytes.Equal(old.catalogWire, s.catalogWire) {
			rows["same_as"] = basis
			rows["ordinal"] = ordinal
			// Even in the unchanged case the browser gets a full current row.
			rows["target"] = s.items[ordinal]
			return rows
		}
	}
	rows["catalog"] = catalog
	return rows
}
