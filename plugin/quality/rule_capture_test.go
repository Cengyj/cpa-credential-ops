package quality

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

func captureFixture(t testing.TB, rules, subjects, group int) *Engine {
	t.Helper()
	en := readViewEngine(t, rules)
	for i := 0; i < subjects; i++ {
		owner := fmt.Sprintf("bench-rule-%04d", (i/group)%rules)
		id := fmt.Sprintf("member-%04d", i)
		d := &CredentialDisposition{
			RuleID: owner, AuthID: id, State: "attention", Operation: disableCredential,
			ActionID: fmt.Sprintf("action-%04d", i/group),
		}
		if group > 1 {
			d.Snapshot.ProviderMechanism = "group_disabled"
			d.Snapshot.ProviderGroupID = fmt.Sprintf("g-%04d", i/group)
			d.Snapshot.Provider = "codex"
			for j := i / group * group; j < min(subjects, i/group*group+group); j++ {
				d.Snapshot.ProviderMembers = append(d.Snapshot.ProviderMembers, fmt.Sprintf("member-%04d", j))
			}
		}
		en.managed[id] = d
	}
	return en
}

func TestCapturedHandlingEqualsLiveChecks(t *testing.T) {
	for _, width := range []int{1, 2, 9} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			en := captureFixture(t, 16, 108, width)
			first := en.managed["member-0000"]
			check := func(step string) {
				t.Helper()
				doc, _, err := en.captureRules(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				all := make(map[string]HandlingSummary)
				for _, row := range doc.Items {
					for _, h := range row.Handling {
						if h.OwnerRuleID != row.ID || all[h.AuthID].AuthID != "" {
							t.Fatal("wrong or duplicate rule")
						}
						all[h.AuthID] = h
					}
				}
				for _, h := range doc.Orphans {
					if en.rules[h.OwnerRuleID] != nil || all[h.AuthID].AuthID != "" {
						t.Fatal("wrong orphan")
					}
					all[h.AuthID] = h
				}
				for id, d := range en.managed {
					got, ok := all[id]
					expect := en.rules[d.RuleID] != nil && activeDisposition(d) || en.orphanedHandlingLocked(d)
					if ok != expect {
						t.Fatalf("%s: visibility mismatch %s", step, id)
					}
					if ok {
						want := en.handlingSummaryLocked(d)
						want.OwnerRuleID = d.RuleID
						if !reflect.DeepEqual(got, want) {
							t.Fatalf("%s: changed handling decision for %s", step, id)
						}
					}
				}
			}
			check("all clear")
			r := en.rules["bench-rule-0002"]
			r.ActionID, r.AuthID = "retained", first.AuthID
			check("independent pause")
			r.ActionID, r.BlockedAuthID = "", first.AuthID
			check("blocked legacy identity")
			r.BlockedAuthID = ""
			en.loginHolds = map[string]*credentialLoginHold{first.AuthID: {State: "identity_conflict"}}
			check("pending login")
			en.loginHolds = nil
			en.credentialWrites = map[string]CredentialDisposition{"pending": *first}
			check("pending write")
			en.credentialWrites = nil
			en.busyAuth = map[string]struct{}{"member-0001": {}}
			check("busy")
			en.busyAuth = nil
			r.DeletionCommandID = "deleting"
			check("deleting")
			r.DeletionCommandID = ""
			en.ruleRevocations = map[string]bool{fingerprint(first.RuleID): true}
			check("revocation")
			en.ruleRevocations = nil
			if width > 1 {
				members := slices.Clone(first.Snapshot.ProviderMembers)
				first.Snapshot.ProviderMembers[1] = first.AuthID
				check("duplicate member")
				first.Snapshot.ProviderMembers = slices.Clone(members)
				slices.Reverse(first.Snapshot.ProviderMembers)
				check("reordered member")
				first.Snapshot.ProviderMembers = members
				first.ActionID = "different-action"
				check("owner changed")
				first.ActionID = en.managed["member-0001"].ActionID
				en.managed["member-0001"].State = "disabled"
				check("mixed states")
				en.managed["member-0001"].State = "attention"
				en.managed["member-0001"].Snapshot.ProviderGroupID = "different"
				check("group changed")
				en.managed["member-0001"].Snapshot.ProviderGroupID = first.Snapshot.ProviderGroupID
			}
			delete(en.rules, first.RuleID)
			check("orphan")
			first.Operation = "pause_credential"
			check("retained orphan pause")
			first.State = "restored"
			check("restored")
		})
	}
}

func TestCapturedWaitSummaryRetainsOnlyPublicFields(t *testing.T) {
	en := readViewEngine(t, 1)
	r := en.rules["bench-rule-0000"]
	r.PendingSchedule = &pendingRuleSchedule{Due: r.NextRun, Accepted: []string{"a"}, WaitingLogins: map[string]string{"b": "blocked"}}
	en.loginHolds = map[string]*credentialLoginHold{"blocked": {State: "unknown"}}
	doc, _, err := en.captureRules(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	saved := doc.Items[0]
	if saved.PendingSchedule == nil || saved.PendingSchedule.Accepted != nil || saved.PendingSchedule.WaitingLogins != nil ||
		saved.PendingSchedule.Due != r.NextRun || saved.timerWaitReason != en.pendingScheduleReasonLocked(r.PendingSchedule) {
		t.Fatal("private queues escaped or reason changed")
	}
	if len(r.PendingSchedule.Accepted) != 1 || len(r.PendingSchedule.WaitingLogins) != 1 {
		t.Fatal("capture mutated scheduler")
	}
	r.PendingSchedule.Due = r.PendingSchedule.Due.Add(1)
	if saved.PendingSchedule.Due != r.NextRun {
		t.Fatal("aliased live rule")
	}
}

// Measure just the locked projection with 1,000 rules. Exclude fixture
// construction, sorting, hashing, transport and independent command checks.
func BenchmarkRuleCaptureWork(b *testing.B) {
	for _, mode := range []string{"empty", "attention", "group", "pending"} {
		b.Run(mode, func(b *testing.B) {
			n, width := 0, 1
			if mode == "attention" {
				n = 2000
			}
			if mode == "group" {
				n, width = 1024, 32
			}
			en := captureFixture(b, 1000, n, width)
			if mode == "pending" {
				accepted := make([]string, 2000)
				for i := range accepted {
					accepted[i] = fmt.Sprintf("accepted-%04d", i)
				}
				for _, r := range en.rules {
					r.PendingSchedule = &pendingRuleSchedule{Due: r.NextRun, Accepted: accepted, DirectoryPending: true}
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				doc, _, err := en.captureRules(context.Background())
				if err != nil || len(doc.Items) != 1000 || len(doc.Orphans) > 0 {
					b.Fatal("capture incomplete")
				}
				if n > 0 {
					count := 0
					for _, r := range doc.Items {
						for _, h := range r.Handling {
							if !h.CanAcknowledge {
								b.Fatal("unexpected rejection")
							}
							count++
						}
					}
					if count != n {
						b.Fatal("missing disposition")
					}
				}
			}
		})
	}
}
