package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"shadow_api/internal/model"
	"shadow_api/internal/repository/sqlrepo"
	"shadow_api/internal/testutil"
)

type comparedDiff struct {
	StepID     string `json:"step_id"`
	Passed     bool   `json:"passed"`
	Summary    string `json:"summary"`
	Comparison struct {
		Status  string `json:"status"`
		Headers string `json:"headers"`
		Body    string `json:"body"`
	} `json:"comparison"`
	HeaderChanges []struct {
		Name   string  `json:"name"`
		Before *string `json:"before"`
		After  *string `json:"after"`
	} `json:"header_changes"`
	Before struct {
		StatusCode int               `json:"status_code"`
		Headers    map[string]string `json:"headers"`
	} `json:"before"`
	After struct {
		StatusCode int               `json:"status_code"`
		Headers    map[string]string `json:"headers"`
	} `json:"after"`
}

func upstream(t *testing.T, status int, version string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Version", version)
		w.WriteHeader(status)
		w.Write([]byte(`{"path":"` + r.URL.Path + `","ok":true}`)) //nolint:errcheck
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestDualRunDiffsCompareStatusHeadersAndBody(t *testing.T) {
	f := runFlow{t: t, h: newTestHandler(t)}
	var suite map[string]any
	json.Unmarshal(f.do(http.MethodPost, "/suites", map[string]any{"name": "compare"}).Body.Bytes(), &suite) //nolint:errcheck
	suiteID := suite["id"].(string)
	// Created out of order on purpose: diffs must come back by step position.
	for _, s := range []struct {
		pos  int
		path string
	}{{2, "/second"}, {1, "/first"}} {
		if w := f.do(http.MethodPost, "/suites/"+suiteID+"/steps", map[string]any{"position": s.pos, "method": "GET", "path": s.path}); w.Code != http.StatusCreated {
			t.Fatalf("create step: %d %s", w.Code, w.Body.String())
		}
	}

	run := f.decodeRun(f.do(http.MethodPost, "/runs/dual", map[string]any{
		"suite_id": suiteID, "base_a": upstream(t, 200, "1"), "base_b": upstream(t, 500, "2"),
	}), http.StatusCreated)

	w := f.do(http.MethodGet, "/runs/"+run.ID+"/diffs", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("diffs: %d %s", w.Code, w.Body.String())
	}
	var diffs []comparedDiff
	if err := json.Unmarshal(w.Body.Bytes(), &diffs); err != nil || len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got %s (%v)", w.Body.String(), err)
	}

	var steps []map[string]any
	json.Unmarshal(f.do(http.MethodGet, "/suites/"+suiteID+"/steps", nil).Body.Bytes(), &steps) //nolint:errcheck
	firstStep := ""
	for _, s := range steps {
		if s["path"] == "/first" {
			firstStep = s["id"].(string)
		}
	}
	if diffs[0].StepID != firstStep {
		t.Fatalf("expected the step at position 1 first, got order %s, %s", diffs[0].StepID, diffs[1].StepID)
	}

	d := diffs[0]
	if d.Passed {
		t.Fatalf("a 200 vs 500 step must not pass: %+v", d)
	}
	if d.Comparison.Status != "diff" || d.Comparison.Headers != "diff" || d.Comparison.Body != "same" {
		t.Fatalf("unexpected comparison %+v", d.Comparison)
	}
	if d.Summary != "status 200 -> 500; 1 header change(s)" {
		t.Fatalf("unexpected summary %q", d.Summary)
	}
	if len(d.HeaderChanges) != 1 || d.HeaderChanges[0].Name != "X-Version" ||
		*d.HeaderChanges[0].Before != "1" || *d.HeaderChanges[0].After != "2" {
		t.Fatalf("expected only X-Version to differ (Date and Content-Length ignored), got %+v", d.HeaderChanges)
	}
	if d.Before.StatusCode != 200 || d.After.StatusCode != 500 {
		t.Fatalf("unexpected status codes %d/%d", d.Before.StatusCode, d.After.StatusCode)
	}
	if d.Before.Headers["X-Version"] != "1" || d.After.Headers["X-Version"] != "2" || d.Before.Headers["Date"] == "" {
		t.Fatalf("expected full response headers on both sides, got %v / %v", d.Before.Headers, d.After.Headers)
	}
}

func TestDiffsWrittenBeforeHeaderComparison(t *testing.T) {
	db := testutil.OpenSQLite(t)
	if err := testutil.MigrateSQLite(t, db, 0, 0); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	repo := sqlrepo.New(db, "sqlite")
	f := runFlow{t: t, h: newTestHandlerWithRepo(repo)}
	suiteID := f.suiteWithStep()
	var steps []map[string]any
	json.Unmarshal(f.do(http.MethodGet, "/suites/"+suiteID+"/steps", nil).Body.Bytes(), &steps) //nolint:errcheck
	stepID := steps[0]["id"].(string)

	ctx := context.Background()
	base := "http://example.test"
	run := &model.Run{ID: "legacy-run", SuiteID: suiteID, Mode: "DUAL", Status: "COMPLETED", BaseA: &base, BaseB: &base, CreatedAt: time.Now()}
	if err := repo.CreateRun(ctx, run); err != nil {
		t.Fatalf("create run: %v", err)
	}
	// Rows as they were written before migration 004: no headers, no
	// per-part comparison.
	for i, v := range []struct {
		variant string
		status  int
	}{{"A", 200}, {"B", 503}} {
		if err := repo.CreateSnapshot(ctx, &model.Snapshot{
			ID: "legacy-snap-" + v.variant, RunID: run.ID, StepID: stepID, Variant: v.variant,
			StatusCode: v.status, Body: `{}`, BodyHash: "h", CreatedAt: time.Now().Add(time.Duration(i) * time.Millisecond),
		}); err != nil {
			t.Fatalf("create snapshot: %v", err)
		}
	}
	if err := repo.CreateDiff(ctx, &model.Diff{ID: "legacy-diff", RunID: run.ID, StepID: stepID, Passed: true, DiffJSON: "[]", Summary: "no changes"}); err != nil {
		t.Fatalf("create diff: %v", err)
	}

	w := f.do(http.MethodGet, "/runs/"+run.ID+"/diffs", nil)
	var diffs []comparedDiff
	if err := json.Unmarshal(w.Body.Bytes(), &diffs); err != nil || len(diffs) != 1 {
		t.Fatalf("expected 1 diff, got %s (%v)", w.Body.String(), err)
	}
	c := diffs[0].Comparison
	if c.Status != "diff" || c.Headers != "unknown" || c.Body != "same" {
		t.Fatalf("legacy diff: unexpected comparison %+v", c)
	}
	if diffs[0].Before.Headers != nil || len(diffs[0].HeaderChanges) != 0 {
		t.Fatalf("legacy diff: expected null headers and no header changes, got %+v", diffs[0])
	}
}
