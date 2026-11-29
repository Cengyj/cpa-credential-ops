package quality

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func commercialOrphanedHandling(t *testing.T, en *Engine) []HandlingSummary {
	t.Helper()
	response := en.Handle(context.Background(), pluginapi.ManagementRequest{Method: http.MethodGet,
		Path: "/v0/management/plugins/credential-ops/rules", Query: url.Values{"offset": {"100"}, "limit": {"1"}}})
	var body struct {
		Orphaned []HandlingSummary `json:"orphaned_handling"`
	}
	if response.StatusCode != http.StatusOK || json.Unmarshal(response.Body, &body) != nil || body.Orphaned == nil {
		t.Fatalf("orphaned records were absent from the public paged query: %s", response.Body)
	}
	if strings.Contains(string(response.Body), `"snapshot"`) || strings.Contains(string(response.Body), "offline-upstream-secret") {
		t.Fatal("public handling projection exposed private credential data")
	}
	return body.Orphaned
}

func TestCommercialDeletedRuleUncertainWriteHasNoOrphanProjection(t *testing.T) {
	f := managementTestFixture(t)
	rule := f.rule(t, disableCredential, true, true)
	f.answers["a"], f.statusFailure = "5", true
	runs, err := f.round(t, rule)
	if err != nil || len(runs) != 1 || runs[0].ActionStatus != "credential_action_uncertain" {
		t.Fatal(runs, err)
	}
	action := f.engine.managed["one"].ActionID
	if err := f.engine.DeleteRule(t.Context(), rule.ID, rule.Revision); err != nil {
		t.Fatal(err)
	}
	if len(commercialOrphanedHandling(t, f.engine)) != 0 || f.engine.managed["one"] != nil || f.engine.runs[runs[0].ID] != nil {
		t.Fatal("ordinary deleted owner left actionable history")
	}
	if err := f.engine.acknowledgeHandling(t.Context(), "", "one", action); err == nil {
		t.Fatal("deleted action remained actionable")
	}
	if len(f.patches) != 1 || f.deletes != 0 || !f.entries["one"].Disabled {
		t.Fatal("cleanup changed CPA")
	}
}

func TestCommercialOrphanedGroupResolutionPreservesAtomicOwnership(t *testing.T) {
	for _, scenario := range []string{"complete", "missing-member", "different-action", "busy-member", "still-disabled", "store-failure"} {
		t.Run(scenario, func(t *testing.T) {
			en, base, rule := retainedProviderGroup(t)
			update := changes()
			for _, old := range en.managed {
				next := *old
				next.State = "attention"
				update.dispositions = append(update.dispositions, &next)
			}
			if err := en.commitLocked(update); err != nil {
				t.Fatal(err)
			}
			// Exercise the legacy acknowledgement adapter independently of the
			// new deletion service, which no longer creates orphaned actions.
			delete(en.rules, rule.ID)
			for _, d := range en.managed {
				d.RuleID, d.AnswerOwnerRuleID = "", ""
			}
			for _, d := range en.managed {
				if err := en.store.Put("meta", dispositionPrefix+d.AuthID, d); err != nil {
					t.Fatal(err)
				}
			}
			if len(commercialOrphanedHandling(t, en)) != 2 {
				t.Fatal("incomplete orphaned group projection")
			}
			remainingRules := fingerprint(en.rules)
			for id, snapshot := range base.snapshots {
				snapshot.Disabled = scenario == "still-disabled" && id == "b"
				base.snapshots[id] = snapshot
			}
			host := &commercialGroupInventoryHost{groupPolicyFixture: base}
			en.host = host
			switch scenario {
			case "missing-member":
				host.omit = "b"
			case "different-action":
				en.managed["b"].ActionID = "different-uncertain-action"
			case "busy-member":
				en.busyAuth["b"] = struct{}{}
			case "store-failure":
				if err := en.store.Close(); err != nil {
					t.Fatal(err)
				}
			}
			err := en.acknowledgeHandling(context.Background(), "", "a", en.managed["a"].ActionID)
			resolved := scenario == "complete"
			if (err == nil) != resolved {
				t.Fatal("unexpected orphan group resolution", scenario, err)
			}
			store := en.store
			if scenario == "store-failure" {
				if en.fault == nil {
					t.Fatal("failed acknowledgement persistence did not fault the engine")
				}
				var err error
				store, err = OpenStore(en.cfg.DataDir, en.cfg.MaxStorageBytes)
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
			}
			for _, id := range []string{"a", "b"} {
				if activeDisposition(en.managed[id]) == resolved || en.managed[id].RuleID != "" {
					t.Fatal("orphan group resolution was partial or transferred ownership", scenario, id)
				}
				var stored CredentialDisposition
				if err := store.Get("meta", dispositionPrefix+id, &stored); err != nil || activeDisposition(&stored) == resolved {
					t.Fatal("orphan group state was not committed atomically", scenario, id, err)
				}
			}
			if len(base.writes) != 0 || en.rules[rule.ID] != nil || fingerprint(en.rules) != remainingRules {
				t.Fatal("orphan group verification wrote CPA or recreated scheduling")
			}
		})
	}
}
