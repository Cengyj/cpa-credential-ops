package quality

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestRenamedPluginRetainsHistoricalPauseWithoutAdoptingOwnership(t *testing.T) {
	for _, withIntent := range []bool{false, true} {
		name := "missing owner evidence"
		if withIntent {
			name = "original owner evidence"
		}
		t.Run(name, func(t *testing.T) {
			en, host, rule := semanticsEngine(t)
			en.host = &observationHost{host}
			rule.ActionID, rule.ActionRevision, rule.ActionRuleRevision = "historical-pause", 2, rule.Revision
			rule.Enabled, rule.BlockedAuthID = false, rule.AuthID
			if err := en.store.Put("rules", rule.ID, rule); err != nil {
				t.Fatal(err)
			}
			intent := Action{AuthID: rule.AuthID, OwnerPlugin: "model-quality", RuleID: rule.ID,
				RuleRevision: rule.ActionRuleRevision, ActionID: rule.ActionID, ActionRevision: rule.ActionRevision}
			if withIntent {
				if err := en.store.Put("meta", "intent:"+intent.ActionID, intent); err != nil {
					t.Fatal(err)
				}
			}
			before, _ := json.Marshal(rule)
			if err := en.load(); err != nil {
				t.Fatal(err)
			}
			actions, err := en.Actions(t.Context())
			if err != nil || len(actions) != 1 || actions[0].ActionID != rule.ActionID || actions[0].Status != "retained_unverified" {
				t.Fatal("historical pause is not visible", actions, err)
			}
			wantOwner := ""
			if withIntent {
				wantOwner = intent.OwnerPlugin
			}
			if actions[0].OwnerPlugin != wantOwner {
				t.Fatal("historical owner was reassigned", actions[0].OwnerPlugin)
			}
			if _, err = en.Submit(t.Context(), lifeConfig()); err == nil || !strings.Contains(err.Error(), "blocked") {
				t.Fatal("historical pause no longer blocks evaluation", err)
			}
			if err = en.Release(t.Context(), rule.ID, rule.ActionID, rule.ActionRevision, false); err == nil {
				t.Fatal("renamed plugin accepted historical release")
			}
			if err = en.Reconcile(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err = en.Prune(en.now().Add(365 * 24 * time.Hour)); err != nil {
				t.Fatal(err)
			}
			var saved Rule
			if err = en.store.Get("rules", rule.ID, &saved); err != nil {
				t.Fatal(err)
			}
			after, _ := json.Marshal(saved)
			if string(before) != string(after) || en.localPause(lifeConfig()) != rule.AuthID {
				t.Fatal("historical pause was cleared or rewritten")
			}
			if withIntent {
				var savedIntent Action
				if err = en.store.Get("meta", "intent:"+intent.ActionID, &savedIntent); err != nil || savedIntent != intent {
					t.Fatal("original pause evidence was changed", savedIntent, err)
				}
			}
			if host.pauseCalls != 0 || host.releaseCalls != 0 || host.executeCalls != 0 || len(en.queue) != 0 {
				t.Fatal("reading historical data caused a host action")
			}
		})
	}
}
