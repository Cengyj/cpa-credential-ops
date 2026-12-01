package quality

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/MoeForge/moego/json"
	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestPelicanBudgetInQuestionCatalog(t *testing.T) {
	en, _ := lifeFixture(t)
	questions := Questions()
	for _, limit := range []int{4096, 12000, 512} {
		settings := en.Config()
		settings.MaxOutputTokens = limit
		if err := en.UpdateConfig(settings); err != nil {
			t.Fatal(err)
		}
		res := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodGet, Path: "/v0/management/plugins/credential-ops/questions"})
		items := ojson.GetBytes(res.Body, "items").Array()
		if res.StatusCode != http.StatusOK || len(items) != len(questions) {
			t.Fatalf("question catalog returned %d with %d items", res.StatusCode, len(items))
		}
		for i, item := range items {
			q := questions[i]
			if item.Get("id").String() != q.ID || item.Get("prompt").String() != q.Prompt || item.Get("version").String() != q.Version || item.Get("answer").Exists() {
				t.Fatalf("question catalog changed its frozen content or disclosed a reference for %s", q.ID)
			}
			hint := item.Get("manual_output_tokens")
			if q.ID == pelicanHTMLQuestionID {
				if hint.Int() != int64(limit) {
					t.Fatalf("HTML budget hint %v, want %d", hint, limit)
				}
			} else if hint.Exists() {
				t.Fatalf("unexpected budget hint for %s", q.ID)
			}
		}
	}
}

func manualPelicanConfig(limit int) RunConfig {
	c := lifeConfig()
	c.QuestionID, c.Judge.Mode = pelicanHTMLQuestionID, "manual"
	c.Parameters = Parameters{MaxTokens: limit, Stream: true}
	return c
}

func runPelicanFromPanel(t *testing.T, en *Engine, c RunConfig) string {
	t.Helper()
	raw, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	body := ojson.NewDoc(raw)
	if c.Parameters.MaxTokens == 0 {
		if err := body.Delete("parameters.max_tokens"); err != nil {
			t.Fatal(err)
		}
	}
	req := pluginapi.ManagementRequest{Method: http.MethodPost, Path: "/v0/management/plugins/credential-ops/runs", Body: body.Bytes(), Headers: http.Header{"Authorization": {"Bearer offline-panel"}}}
	res := en.Handle(t.Context(), req)
	id := ojson.GetBytes(res.Body, "run_id").String()
	if res.StatusCode != http.StatusAccepted || id == "" {
		t.Fatalf("manual admission returned %d: %s", res.StatusCode, res.Body)
	}
	if len(en.queue) != 1 {
		t.Fatalf("expected one admitted manual run, got %d", len(en.queue))
	}
	en.execute(<-en.queue)
	return id
}

func pelicanDetail(t *testing.T, en *Engine, id string) Run {
	t.Helper()
	res := en.Handle(t.Context(), pluginapi.ManagementRequest{Method: http.MethodGet, Path: "/v0/management/plugins/credential-ops/runs/detail", Query: url.Values{"id": {id}}})
	var run Run
	if err := json.Unmarshal(res.Body, &run); err != nil || res.StatusCode != http.StatusOK || run.ID != id || run.Status != "completed" || len(run.Samples) != 1 {
		t.Fatalf("invalid manual detail, status %d: %s (%v)", res.StatusCode, res.Body, err)
	}
	if run.Config.Question.Version != "2" || run.Config.Question.ID != pelicanHTMLQuestionID || ojson.GetBytes(res.Body, "config.question.manual_output_tokens").Exists() {
		t.Fatal("catalog metadata changed the frozen question")
	}
	return run
}

func TestPelicanManualBudgetThroughNativeStream(t *testing.T) {
	en, _, _ := semanticsEngine(t)
	document := "<!doctype html><html><body><svg>" + strings.Repeat("<circle/>", 300) + "</svg></body></html>"
	var previousID string
	for _, budget := range []int{2048, 0} {
		host := offlineStreamHost(t)
		en.host = host
		chunks := make([][]byte, 1)
		var wireLimit int
		counts := attachNativeStream(t, host, chunks, func(req pluginapi.HostModelExecutionRequest) {
			wireLimit = int(ojson.GetBytes(req.Body, "max_tokens").Int())
			if !req.Stream || wireLimit <= 0 {
				t.Fatalf("invalid native stream budget %d", wireLimit)
			}
			// The fake model charges one output token per ASCII byte.
			end, finish := min(wireLimit, len(document)), "stop"
			if end < len(document) {
				finish = "length"
			}
			chunks[0] = nativeStreamEvent(t, document[:end], finish)
		})
		id := runPelicanFromPanel(t, en, manualPelicanConfig(budget))
		run := pelicanDetail(t, en, id)
		sample := run.Samples[0]
		if wireLimit != run.Config.Parameters.MaxTokens || run.ActionStatus != "not_applicable" || sample.QualityVerdict != "unknown" || sample.Comparable || sample.Evidence.Verified || counts.opens != 1 || counts.closes != 1 {
			t.Fatalf("manual execution changed status, evidence or stream count: %+v, %+v", sample, counts)
		}
		if budget == 2048 {
			if run.Config.Parameters.MaxTokens != 2048 || sample.ExecutionStatus != "incomplete" || sample.Output != document[:2048] || sample.Reason != "response output token limit reached" {
				t.Fatal("the old explicit budget should preserve exactly the available partial HTML and its reason")
			}
			previousID = id
		} else {
			if run.Config.Parameters.MaxTokens != 4096 || sample.ExecutionStatus != "completed" || sample.Output != document || id == previousID {
				t.Fatal("the fresh manual request did not complete the full HTML document with the configured budget")
			}
			previous := pelicanDetail(t, en, previousID)
			if previous.Config.Parameters.MaxTokens != 2048 || previous.Samples[0].Output != document[:2048] || previous.Config.Question != run.Config.Question {
				t.Fatal("the second run changed its predecessor's question, budget or answer")
			}
		}
	}
	if en.budget.Calls != 2 || en.budget.ReservedTokens != 2048+4096 || len(en.budgetPending) != 0 {
		t.Fatal("unexpected token reservation or duplicate upstream calls", en.budget)
	}
}

func TestPelicanManualBudgetThroughCodexResponses(t *testing.T) {
	f := newConfigAdapterFixture(t)
	en, _, _ := semanticsEngine(t)
	en.host = f.host
	settings := en.Config()
	settings.MaxOutputTokens = 12000
	if err := en.UpdateConfig(settings); err != nil {
		t.Fatal(err)
	}
	route := codexFixtureRoute(t, f)
	c := manualPelicanConfig(0)
	c.AuthID, c.Provider, c.ExpectedObjectType, c.ExpectedAuthIndex, c.Models = route.id, route.executor, objectProvider, route.index, []string{"alias"}
	f.answer = "<html><body><svg></svg></body></html>"
	run := pelicanDetail(t, en, runPelicanFromPanel(t, en, c))
	if run.Config.Parameters.MaxTokens != 12000 || f.lastRequest["max_output_tokens"] != float64(12000) || run.Samples[0].Output != f.answer || run.Samples[0].QualityVerdict != "unknown" || f.calls != 1 || f.writes != 0 {
		t.Fatal("the selected Codex route did not receive the configured Responses budget once")
	}
}

func TestPelicanManualReceiptMatchesAtBothAdmissionChecks(t *testing.T) {
	for _, tc := range []struct {
		name         string
		legacy       bool
		first, retry int
		changeModel  bool
		wantConflict bool
	}{
		{name: "previous default", legacy: true},
		{name: "previous explicit", legacy: true, first: 512, retry: 512},
		{name: "previous custom budget then omitted", legacy: true, first: 512, wantConflict: true},
		{name: "previous different budget", legacy: true, retry: 4096, wantConflict: true},
		{name: "previous different model", legacy: true, changeModel: true, wantConflict: true},
		{name: "current default"},
		{name: "current default then explicitly equal", retry: 4096, wantConflict: true},
		{name: "current explicit then omitted", first: 2048, wantConflict: true},
	} {
		for _, timing := range []string{"before inventory", "during inventory"} {
			t.Run(tc.name+"/"+timing, func(t *testing.T) {
				en, host := lifeFixture(t)
				request := manualPelicanConfig(tc.first)
				request.IdempotencyKey = "offline-pelican-receipt"
				retry := request
				retry.Parameters.MaxTokens = tc.retry
				if tc.changeModel {
					retry.Models = []string{"b"}
				}
				var first *Run
				accept := func(ctx context.Context) error {
					if tc.legacy && request.Parameters.MaxTokens == 0 {
						request.Parameters.MaxTokens = 2048
					}
					var err error
					first, err = en.Submit(ctx, request)
					if err != nil || !tc.legacy {
						return err
					}
					// Before the upgrade the receipt hashed the validated configuration.
					if err := en.validateManual(&request); err != nil {
						return err
					}
					return en.store.Put("idempotency", request.IdempotencyKey, runReceipt{ID: first.ID, Hash: fingerprint(request)})
				}
				var got *Run
				var err error
				if timing == "before inventory" {
					if err := accept(t.Context()); err != nil {
						t.Fatal(err)
					}
					got, err = en.Submit(t.Context(), retry)
				} else {
					en.mu.Lock()
					got, err = en.submitLocked(t.Context(), retry, "", 0, func(ctx context.Context) ([]Target, error) {
						if err := accept(ctx); err != nil {
							return nil, err
						}
						return host.Targets(ctx)
					}, nil, nil)
					en.mu.Unlock()
				}
				if first == nil || len(en.queue) != 1 || len(en.runs) != 1 || len(host.calls) != 0 {
					t.Fatal("the receipt allowed duplicate admission or dispatch", err)
				}
				if tc.wantConflict {
					if err == nil || !strings.Contains(err.Error(), "conflict: idempotency key") || got != nil {
						t.Fatal("different input reused the saved receipt", err)
					}
				} else if err != nil || got == nil || got.ID != first.ID || got.Config.Parameters.MaxTokens != first.Config.Parameters.MaxTokens {
					t.Fatal("same request did not return its original frozen run", err)
				}
			})
		}
	}
}

func TestPelicanManualDefaultReceiptAfterSettingsAndDeletion(t *testing.T) {
	en, host := lifeFixture(t)
	c := manualPelicanConfig(0)
	c.IdempotencyKey = "offline-pelican-default"
	original, err := en.Submit(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	settings := en.Config()
	settings.MaxOutputTokens = 512
	if err := en.UpdateConfig(settings); err != nil {
		t.Fatal(err)
	}
	same, err := en.Submit(t.Context(), c)
	if err != nil || same.ID != original.ID || same.Config.Parameters.MaxTokens != 4096 || len(en.queue) != 1 {
		t.Fatal("retry after a settings change replaced the frozen budget", err)
	}
	if err := en.Cancel(original.ID); err != nil {
		t.Fatal(err)
	}
	if err := en.DeleteManualRun(original.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := en.Submit(t.Context(), c); err == nil || !strings.Contains(err.Error(), "gone:") || len(en.runs) != 0 || len(host.calls) != 0 {
		t.Fatal("a surviving receipt allowed a deleted manual test to run again", err)
	}
}

func TestRuleDefaultOutputBudget(t *testing.T) {
	en, _ := lifeFixture(t)
	rule, err := en.SaveRule(t.Context(), Rule{RunConfig: manualPelicanConfig(0), Action: "observe_only", Enabled: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	run, err := en.RunRule(t.Context(), rule.ID)
	if err != nil || run.Config.Parameters.MaxTokens != en.Config().MaxOutputTokens || run.Source != "scheduled_probe" {
		t.Fatal("rule did not use the instance output ceiling", err)
	}
}
