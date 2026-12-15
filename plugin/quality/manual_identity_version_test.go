package quality

import (
	"strings"
	"testing"
)

func TestManualVersionCannotFollowReplacementOnSameIndex(t *testing.T) {
	file := scopedTarget("fixture", "a")
	file.IdentityVersion = "version-2"
	en, host, _ := scopeFixture(t, file)
	cfg := RunConfig{AuthID: file.AuthID, Provider: file.Provider, Models: []string{"a"}, QuestionID: "logic-candy",
		ExpectedObjectType: objectOAuth, ExpectedAuthIndex: file.AuthIndex, ExpectedIdentityVersion: "version-1", IdempotencyKey: "version-check"}
	if _, err := en.Submit(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("stale identity accepted: %v", err)
	}
	if len(en.queue) != 0 || host.executeCalls != 0 {
		t.Fatal("stale identity caused work")
	}
	cfg.ExpectedIdentityVersion = file.IdentityVersion
	run, err := en.Submit(t.Context(), cfg)
	if err != nil || run.Config.IdentityVersion != cfg.ExpectedIdentityVersion {
		t.Fatal("current version was not frozen", err)
	}
	cfg.ExpectedIdentityVersion = "version-3"
	if _, err := en.Submit(t.Context(), cfg); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatal("receipt did not bind the selected version", err)
	}
	if err := selectRuleObjects(&Rule{RunConfig: cfg}, nil); err == nil {
		t.Fatal("rule accepted a manual binding")
	}
}
