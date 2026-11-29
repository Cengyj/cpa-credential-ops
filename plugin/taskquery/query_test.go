package taskquery

import (
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"
)

func fixtureProvider(name string, rows *[]Summary) Provider {
	return Provider{Name: name, Scan: func(emit func(Summary) error) error {
		for _, row := range *rows {
			if err := emit(row); err != nil {
				return err
			}
		}
		return nil
	}, Detail: func(ref string) (Summary, error) {
		for _, row := range *rows {
			if row.Ref == ref {
				return row, nil
			}
		}
		return Summary{}, ErrNotFound
	}}
}

func TestCursorVisitsMoreThan200TasksWithoutRepeatAfterInsertOrProgress(t *testing.T) {
	base := time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC)
	quality, accounts := []Summary{}, []Summary{}
	for i := 0; i < 517; i++ {
		at := base.Add(time.Duration(i/3) * time.Second)
		row := Summary{Ref: fmt.Sprintf("task:%04d", i), ID: fmt.Sprint(i), Domain: "quality", CreatedAt: &at, Status: "running", Active: true}
		if i%2 == 0 {
			quality = append(quality, row)
		} else {
			row.Domain = "accounts"
			accounts = append(accounts, row)
		}
	}
	providers := []Provider{fixtureProvider("quality", &quality), fixtureProvider("accounts", &accounts)}
	query := url.Values{"limit": {"37"}}
	seen := map[string]bool{}
	for pageNo := 0; ; pageNo++ {
		page, err := Query(query, providers, base.Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if page.Partial || len(page.Items) > 37 {
			t.Fatal("invalid bounded page")
		}
		for _, row := range page.Items {
			if seen[row.Ref] {
				t.Fatalf("task repeated: %s", row.Ref)
			}
			seen[row.Ref] = true
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" {
			t.Fatal("missing continuation")
		}
		query.Set("cursor", page.NextCursor)
		if pageNo == 0 {
			later := base.Add(time.Hour)
			quality = append(quality, Summary{Ref: "task:new", ID: "new", Domain: "quality", CreatedAt: &later})
			for i := range accounts {
				accounts[i].Status = "completed"
				accounts[i].Active = false
				accounts[i].UpdatedAt = &later
			}
		}
	}
	if len(seen) != 517 || seen["task:new"] {
		t.Fatalf("cursor shifted with live updates: %d", len(seen))
	}
}

func TestCursorBoundToFiltersAndPartialReadDoesNotLeakSourcePrefix(t *testing.T) {
	rows := []Summary{{Ref: "one", ID: "1", Domain: "quality", Kind: "manual_test"}, {Ref: "two", ID: "2", Domain: "quality", Kind: "manual_test"}}
	providers := []Provider{fixtureProvider("quality", &rows)}
	page, err := Query(url.Values{"limit": {"1"}}, providers, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Query(url.Values{"cursor": {page.NextCursor}, "kind": {"login"}}, providers, time.Now()); err == nil {
		t.Fatal("cursor reused with different filter")
	}
	providers = append(providers, Provider{Name: "accounts", Scan: func(emit func(Summary) error) error {
		_ = emit(Summary{Ref: "incomplete", ID: "incomplete", Domain: "accounts"})
		return errors.New("private diagnostic")
	}})
	page, err = Query(url.Values{}, providers, time.Now())
	if err != nil || !page.Partial || len(page.Items) != 2 || page.Counts.Total != 2 || len(page.Errors) != 1 || page.Errors[0].Source != "accounts" || page.NextCursor != "" {
		t.Fatalf("broken source contaminated result: %#v %v", page, err)
	}
}

func TestActiveAttentionAndExecutionCountsRemainSeparate(t *testing.T) {
	rows := []Summary{{Ref: "running", ID: "1", Domain: "quality", Active: true}, {Ref: "failed-sample", ID: "2", Domain: "quality", Status: "completed", NeedsAttention: true, Progress: Progress{Completed: 1, Failed: 1}}, {Ref: "unjudged", ID: "3", Domain: "quality", Status: "completed", Progress: Progress{Completed: 1, Succeeded: 1}, Quality: &Quality{Unknown: 1}}}
	providers := []Provider{fixtureProvider("quality", &rows)}
	page, err := Query(url.Values{}, providers, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if page.Counts != (Counts{Total: 3, Active: 1, Attention: 1}) {
		t.Fatal(page.Counts)
	}
	page, err = Query(url.Values{"state": {"attention"}}, providers, time.Now())
	if err != nil || len(page.Items) != 1 || page.Items[0].Ref != "failed-sample" {
		t.Fatal(page, err)
	}
}

func BenchmarkBoundedTaskMerge10000(b *testing.B) {
	rows := make([]Summary, 10000)
	now := time.Now()
	for i := range rows {
		at := now.Add(time.Duration(i) * time.Second)
		rows[i] = Summary{Ref: fmt.Sprint(i), ID: fmt.Sprint(i), Domain: "quality", CreatedAt: &at}
	}
	providers := []Provider{fixtureProvider("quality", &rows)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Query(url.Values{"limit": {"30"}}, providers, now); err != nil {
			b.Fatal(err)
		}
	}
}

func TestPresentOmitsElapsedWhenClockMovesBackwards(t *testing.T) {
	end := time.Unix(500, 0)
	created := end.Add(time.Microsecond)
	for _, row := range []Summary{
		{CreatedAt: &created, CompletedAt: &end},
		{CreatedAt: &created, Active: true},
	} {
		if Present(row, end).ElapsedMS != nil {
			t.Fatal("an earlier end time must not appear as a measured zero")
		}
	}
	if got := Present(Summary{CreatedAt: &end, CompletedAt: &end}, end).ElapsedMS; got == nil || *got != 0 {
		t.Fatal("an observed zero duration should remain visible")
	}
}
