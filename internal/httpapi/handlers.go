package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"

	"shadow_api/internal/config"
	"shadow_api/internal/model"
	"shadow_api/internal/repository"
	"shadow_api/internal/runner"
	"shadow_api/internal/validation"
)

type Handler struct {
	repo   repository.Repository
	runner *runner.Runner
}

func New(repo repository.Repository, cfg *config.Config) http.Handler {
	h := &Handler{repo: repo, runner: runner.New(repo, cfg)}
	mux := http.NewServeMux()

	mux.HandleFunc("/health", h.handleHealth)
	mux.HandleFunc("/ready", h.handleReady)
	mux.HandleFunc("/suites", h.handleSuites)
	mux.HandleFunc("/suites/", h.handleSuitesByID)
	mux.HandleFunc("/steps/", h.handleStepsByID)
	mux.HandleFunc("/runs/dual", h.handleRunDual)
	mux.HandleFunc("/runs/single/start", h.handleRunSingleStart)
	mux.HandleFunc("/runs/", h.handleRuns)
	mux.Handle("/docs/", serveSwagger())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, errors.New("not found"))
	})

	return corsMiddleware(contentTypeMiddleware(mux))
}

func (h *Handler) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) handleReady(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}

	// Readiness checks DB connectivity by querying an existing lightweight operation.
	if _, err := h.repo.ListSuites(r.Context()); err != nil {
		writeError(w, http.StatusServiceUnavailable, errors.New("database not ready"))
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func (h *Handler) handleSuites(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.listSuites(w, r)
	case http.MethodPost:
		h.createSuite(w, r)
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (h *Handler) handleSuitesByID(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/suites/")
	if path == "" {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}

	if strings.HasSuffix(path, "/steps") {
		suiteID := strings.TrimSuffix(path, "/steps")
		if suiteID == "" {
			writeError(w, http.StatusNotFound, errors.New("not found"))
			return
		}
		switch r.Method {
		case http.MethodGet:
			h.listSteps(w, r, suiteID)
		case http.MethodPost:
			h.createStep(w, r, suiteID)
		default:
			writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
		}
		return
	}

	if strings.Contains(path, "/") {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.getSuite(w, r, path)
	case http.MethodDelete:
		h.deleteSuite(w, r, path)
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodDelete)
	}
}

func (h *Handler) handleStepsByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/steps/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}

	switch r.Method {
	case http.MethodPut:
		h.updateStep(w, r, id)
	case http.MethodDelete:
		h.deleteStep(w, r, id)
	default:
		writeMethodNotAllowed(w, http.MethodPut, http.MethodDelete)
	}
}

func (h *Handler) handleRunDual(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}

	var req struct {
		SuiteID string `json:"suite_id"`
		BaseA   string `json:"base_a"`
		BaseB   string `json:"base_b"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateRequiredString(req.SuiteID, "suite_id"); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateURL(req.BaseA); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("base_a: "+err.Error()))
		return
	}
	if err := validation.ValidateURL(req.BaseB); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("base_b: "+err.Error()))
		return
	}

	if _, err := h.repo.GetSuite(r.Context(), req.SuiteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("suite not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	baseA := req.BaseA
	baseB := req.BaseB
	run := &model.Run{
		ID:        uuid.NewString(),
		SuiteID:   req.SuiteID,
		Mode:      "DUAL",
		Status:    "RUNNING",
		BaseA:     &baseA,
		BaseB:     &baseB,
		CreatedAt: time.Now().UTC(),
	}
	if err := h.repo.CreateRun(r.Context(), run); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	steps, err := h.repo.ListStepsBySuite(r.Context(), req.SuiteID)
	if err == nil {
		err = h.runner.RunDual(r.Context(), run, steps)
	}
	h.finishRun(w, r, run, err, "COMPLETED", http.StatusCreated)
}

func (h *Handler) handleRunSingleStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}

	var req struct {
		SuiteID string `json:"suite_id"`
		Base    string `json:"base"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateRequiredString(req.SuiteID, "suite_id"); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateURL(req.Base); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("base: "+err.Error()))
		return
	}

	if _, err := h.repo.GetSuite(r.Context(), req.SuiteID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("suite not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	base := req.Base
	run := &model.Run{
		ID:         uuid.NewString(),
		SuiteID:    req.SuiteID,
		Mode:       "SINGLE",
		Status:     "RUNNING",
		BaseSingle: &base,
		CreatedAt:  time.Now().UTC(),
	}
	if err := h.repo.CreateRun(r.Context(), run); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	steps, err := h.repo.ListStepsBySuite(r.Context(), req.SuiteID)
	if err == nil {
		err = h.runner.RunSingleBefore(r.Context(), run, steps)
	}
	h.finishRun(w, r, run, err, "WAITING_USER", http.StatusCreated)
}

func (h *Handler) handleRuns(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/runs/")
	if path == "" {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}

	if strings.HasSuffix(path, "/continue") {
		runID := strings.TrimSuffix(path, "/continue")
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		h.continueRun(w, r, runID)
		return
	}

	if strings.HasSuffix(path, "/diffs") {
		runID := strings.TrimSuffix(path, "/diffs")
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, http.MethodGet)
			return
		}
		h.listDiffs(w, r, runID)
		return
	}

	if strings.Contains(path, "/") {
		writeError(w, http.StatusNotFound, errors.New("not found"))
		return
	}

	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	h.getRun(w, r, path)
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request, id string) {
	run, err := h.repo.GetRun(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("run not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, run)
}

// snapshotView exposes a compared response. Body is returned as raw JSON when
// the stored body is valid JSON, otherwise as a plain string.
type snapshotView struct {
	Variant    string `json:"variant"`
	StatusCode int    `json:"status_code"`
	LatencyMs  int64  `json:"latency_ms"`
	Bytes      int64  `json:"bytes"`
	BodyHash   string `json:"body_hash"`
	// Headers is null for snapshots taken before headers were stored.
	Headers json.RawMessage `json:"headers"`
	Body    any             `json:"body"`
}

// comparisonView says, per part of the response, whether the two sides are
// "same" or "diff". Headers are "unknown" for runs from before headers were
// stored.
type comparisonView struct {
	Status  string `json:"status"`
	Headers string `json:"headers"`
	Body    string `json:"body"`
}

type diffView struct {
	model.Diff
	Comparison    comparisonView  `json:"comparison"`
	HeaderChanges json.RawMessage `json:"header_changes"`
	Before        *snapshotView   `json:"before"`
	After         *snapshotView   `json:"after"`
}

func sameOrDiff(match bool) string {
	if match {
		return "same"
	}
	return "diff"
}

// newDiffView fills the comparison from the stored columns, falling back to
// the snapshots and the passed flag for diffs written before they existed.
func newDiffView(d model.Diff, before, after *model.Snapshot) diffView {
	v := diffView{Diff: d, HeaderChanges: json.RawMessage("[]")}
	if before != nil {
		v.Before = newSnapshotView(*before)
	}
	if after != nil {
		v.After = newSnapshotView(*after)
	}

	switch {
	case d.StatusMatch != nil:
		v.Comparison.Status = sameOrDiff(*d.StatusMatch)
	case before != nil && after != nil:
		v.Comparison.Status = sameOrDiff(before.StatusCode == after.StatusCode)
	default:
		v.Comparison.Status = "unknown"
	}

	// Before the comparison columns, passed meant "bodies are equal".
	bodyMatch := d.Passed
	if d.BodyMatch != nil {
		bodyMatch = *d.BodyMatch
	}
	v.Comparison.Body = sameOrDiff(bodyMatch)

	v.Comparison.Headers = "unknown"
	if d.HeadersMatch != nil {
		v.Comparison.Headers = sameOrDiff(*d.HeadersMatch)
	}
	if d.HeaderChangesJSON != nil && json.Valid([]byte(*d.HeaderChangesJSON)) {
		v.HeaderChanges = json.RawMessage(*d.HeaderChangesJSON)
	}
	return v
}

func (h *Handler) listDiffs(w http.ResponseWriter, r *http.Request, runID string) {
	run, err := h.repo.GetRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("run not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	diffs, err := h.repo.ListDiffsByRun(r.Context(), runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	snaps, err := h.repo.ListSnapshotsByRun(r.Context(), runID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	// Latest snapshot per step+variant (snapshots are ordered by created_at).
	latest := make(map[string]model.Snapshot, len(snaps))
	for _, s := range snaps {
		latest[s.StepID+"|"+s.Variant] = s
	}
	beforeVariant, afterVariant := "A", "B"
	if run.Mode == "SINGLE" {
		beforeVariant, afterVariant = "BEFORE", "AFTER"
	}

	views := make([]diffView, 0, len(diffs))
	for _, d := range diffs {
		var before, after *model.Snapshot
		if s, ok := latest[d.StepID+"|"+beforeVariant]; ok {
			before = &s
		}
		if s, ok := latest[d.StepID+"|"+afterVariant]; ok {
			after = &s
		}
		views = append(views, newDiffView(d, before, after))
	}
	writeJSON(w, http.StatusOK, views)
}

func newSnapshotView(s model.Snapshot) *snapshotView {
	var body any = s.Body
	if json.Valid([]byte(s.Body)) {
		body = json.RawMessage(s.Body)
	}
	v := &snapshotView{
		Variant:    s.Variant,
		StatusCode: s.StatusCode,
		LatencyMs:  s.LatencyMs,
		Bytes:      s.Bytes,
		BodyHash:   s.BodyHash,
		Headers:    json.RawMessage("null"),
		Body:       body,
	}
	if s.HeadersJSON != nil && json.Valid([]byte(*s.HeadersJSON)) {
		v.Headers = json.RawMessage(*s.HeadersJSON)
	}
	return v
}

func (h *Handler) continueRun(w http.ResponseWriter, r *http.Request, runID string) {
	run, err := h.repo.GetRun(r.Context(), runID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("run not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	if run.Mode != "SINGLE" || run.Status != "WAITING_USER" {
		writeError(w, http.StatusBadRequest, errors.New("run is not in WAITING_USER state"))
		return
	}

	steps, err := h.repo.ListStepsBySuite(r.Context(), run.SuiteID)
	if err == nil {
		err = h.runner.RunSingleAfter(r.Context(), run, steps)
	}
	h.finishRun(w, r, run, err, "COMPLETED", http.StatusOK)
}

// finishRun saves how a run ended and writes the run as the response. A run
// that failed is saved as FAILED with the reason, and is still returned with
// successCode: the run exists and its status says what happened. Only a failure
// to save the status is a 500.
//
// The status is written with a context that is not canceled when the client
// disconnects, so an abandoned request does not leave the run stuck in RUNNING.
func (h *Handler) finishRun(w http.ResponseWriter, r *http.Request, run *model.Run, runErr error, nextStatus string, successCode int) {
	ctx := context.WithoutCancel(r.Context())

	if runErr != nil {
		reason := runErr.Error()
		if err := h.repo.FailRun(ctx, run.ID, reason); err != nil {
			log.Printf("run %s failed (%v) and saving FAILED failed: %v", run.ID, runErr, err)
			writeError(w, http.StatusInternalServerError, errors.New("run failed and its FAILED status could not be saved"))
			return
		}
		run.Status = "FAILED"
		run.Error = &reason
		writeJSON(w, successCode, run)
		return
	}

	if err := h.repo.UpdateRunStatus(ctx, run.ID, nextStatus); err != nil {
		log.Printf("run %s finished and saving %s failed: %v", run.ID, nextStatus, err)
		writeError(w, http.StatusInternalServerError, errors.New("run finished but its "+nextStatus+" status could not be saved"))
		return
	}
	run.Status = nextStatus
	writeJSON(w, successCode, run)
}

func (h *Handler) createSuite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, errors.New("name is required"))
		return
	}

	suite := &model.Suite{ID: uuid.NewString(), Name: req.Name}
	if err := h.repo.CreateSuite(r.Context(), suite); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusCreated, suite)
}

func (h *Handler) listSuites(w http.ResponseWriter, r *http.Request) {
	suites, err := h.repo.ListSuites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, suites)
}

func (h *Handler) getSuite(w http.ResponseWriter, r *http.Request, id string) {
	suite, err := h.repo.GetSuite(r.Context(), id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, errors.New("suite not found"))
			return
		}
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, suite)
}

func (h *Handler) deleteSuite(w http.ResponseWriter, r *http.Request, id string) {
	err := h.repo.DeleteSuite(r.Context(), id)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, errors.New("suite not found"))
	case errors.Is(err, repository.ErrSuiteHasRunningRun):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

func (h *Handler) createStep(w http.ResponseWriter, r *http.Request, suiteID string) {
	var req struct {
		Position       int     `json:"position"`
		Method         string  `json:"method"`
		Path           string  `json:"path"`
		HeadersJSON    string  `json:"headers_json"`
		BodyText       string  `json:"body_text"`
		ExtractorsJSON *string `json:"extractors_json"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateHTTPMethod(req.Method); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("method: "+err.Error()))
		return
	}
	if err := validation.ValidateRequiredString(req.Path, "path"); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.HeadersJSON) != "" {
		if err := validation.ValidateJSONString(req.HeadersJSON); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("headers_json: "+err.Error()))
			return
		}
	}
	if req.ExtractorsJSON != nil && strings.TrimSpace(*req.ExtractorsJSON) != "" {
		if err := validation.ValidateJSONString(*req.ExtractorsJSON); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("extractors_json: "+err.Error()))
			return
		}
	}

	step := &model.SuiteStep{
		ID:             uuid.NewString(),
		SuiteID:        suiteID,
		Position:       req.Position,
		Method:         strings.ToUpper(req.Method),
		Path:           req.Path,
		HeadersJSON:    req.HeadersJSON,
		BodyText:       req.BodyText,
		ExtractorsJSON: req.ExtractorsJSON,
	}
	if err := h.repo.CreateStep(r.Context(), step); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusCreated, step)
}

func (h *Handler) listSteps(w http.ResponseWriter, r *http.Request, suiteID string) {
	steps, err := h.repo.ListStepsBySuite(r.Context(), suiteID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, steps)
}

func (h *Handler) updateStep(w http.ResponseWriter, r *http.Request, id string) {
	var req struct {
		Position       int     `json:"position"`
		Method         string  `json:"method"`
		Path           string  `json:"path"`
		HeadersJSON    string  `json:"headers_json"`
		BodyText       string  `json:"body_text"`
		ExtractorsJSON *string `json:"extractors_json"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if err := validation.ValidateHTTPMethod(req.Method); err != nil {
		writeError(w, http.StatusBadRequest, errors.New("method: "+err.Error()))
		return
	}
	if err := validation.ValidateRequiredString(req.Path, "path"); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(req.HeadersJSON) != "" {
		if err := validation.ValidateJSONString(req.HeadersJSON); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("headers_json: "+err.Error()))
			return
		}
	}
	if req.ExtractorsJSON != nil && strings.TrimSpace(*req.ExtractorsJSON) != "" {
		if err := validation.ValidateJSONString(*req.ExtractorsJSON); err != nil {
			writeError(w, http.StatusBadRequest, errors.New("extractors_json: "+err.Error()))
			return
		}
	}

	step := &model.SuiteStep{
		ID:             id,
		Position:       req.Position,
		Method:         strings.ToUpper(req.Method),
		Path:           req.Path,
		HeadersJSON:    req.HeadersJSON,
		BodyText:       req.BodyText,
		ExtractorsJSON: req.ExtractorsJSON,
	}
	if err := h.repo.UpdateStep(r.Context(), step); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, step)
}

func (h *Handler) deleteStep(w http.ResponseWriter, r *http.Request, id string) {
	if err := h.repo.DeleteStep(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]any{
		"error":     err.Error(),
		"timestamp": time.Now().UTC(),
	})
}

func writeMethodNotAllowed(w http.ResponseWriter, allowed ...string) {
	w.Header().Set("Allow", strings.Join(allowed, ", "))
	writeError(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
}
