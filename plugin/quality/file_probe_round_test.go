package quality

import (
	"fmt"
	"testing"
	"time"
)

func TestQueuedFileProbePinsIndexAcrossRefresh(t *testing.T) {
	for _, all := range []bool{false, true} {
		for _, change := range []string{"refresh", "reindex", "reused_index"} {
			t.Run(fmt.Sprintf("all=%t/%s", all, change), func(t *testing.T) {
				f := managementTestFixture(t)
				r := f.rule(t, disableCredential, all, false)
				f.answers["a"] = "5"
				receipt, err := f.engine.dispatchRule(t.Context(), r.ID, r.Revision, false)
				if err != nil || receipt.Count != 1 {
					t.Fatal(receipt, err)
				}
				task := f.engine.nextRunnableLocked()
				if task == nil || task.frozen.ManagedProbe == nil || task.frozen.ManagedProbe.AuthIndex != "one" {
					t.Fatal("expected a queued file probe at the original CPA index")
				}

				target := f.entries["one"]
				target.UpdatedAt = target.UpdatedAt.Add(time.Minute)
				target.ModTime = target.UpdatedAt
				f.changedContent = true
				if change != "refresh" {
					delete(f.entries, target.AuthIndex)
					target.AuthIndex = "new-index"
				}
				f.entries[target.AuthIndex] = target
				if change == "reused_index" {
					other := target
					other.ID, other.Name, other.AuthIndex = "another-file", "another-file.json", "one"
					f.entries[other.AuthIndex] = other
				}

				f.engine.executeTask(task)
				run, err := f.engine.Run(task.id)
				if err != nil {
					t.Fatal(err)
				}
				if change != "refresh" {
					if f.probes != 0 || f.deletes != 0 || len(f.patches) != 0 || len(run.Samples) != 0 || run.Status != "blocked" && run.Status != "failed" {
						t.Fatalf("index change did not block the run: status=%s samples=%d probes=%d patches=%v deletes=%d", run.Status, len(run.Samples), f.probes, f.patches, f.deletes)
					}
					return
				}
				if run.Status != "completed" || run.ActionStatus != "credential_suspended" || f.probes != len(r.Models) || len(f.patches) != 1 || !f.entries[target.AuthIndex].Disabled {
					t.Fatalf("refreshed file round: status=%s action=%s probes=%d patches=%v", run.Status, run.ActionStatus, f.probes, f.patches)
				}
				for _, sample := range run.Samples {
					if sample.ExecutionStatus != "completed" || sample.Evidence.AuthID != target.ID {
						t.Fatalf("sample did not reach the selected file: %+v", sample)
					}
				}
			})
		}
	}
}
