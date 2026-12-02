package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	headerScenario  = "X-Mock-Scenario"
	headerDelayMs   = "X-Mock-Delay-Ms"
	headerSizeBytes = "X-Mock-Size-Bytes"
	headerSide      = "X-Mock-Side"

	adminPrefix = "/__mock/"

	defaultDelayMs   = 300
	maxDelayMs       = 10000
	defaultSizeBytes = 2 * 1024 * 1024
	maxSizeBytes     = 16 * 1024 * 1024
)

// scenario builds the response for one side. side is "A" or "B".
type scenario func(w http.ResponseWriter, r *http.Request, side string)

var scenarios = map[string]scenario{
	"same":    scenarioSame,
	"body":    scenarioBody,
	"ignored": scenarioIgnored,
	"status":  scenarioStatus,
	"array":   scenarioArray,
	"text":    scenarioText,
	"slow":    scenarioSlow,
	"large":   scenarioLarge,
}

func scenarioNames() []string {
	names := make([]string, 0, len(scenarios))
	for n := range scenarios {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// listener holds the per-listener state: its name and which side it serves.
type listener struct {
	name string

	mu   sync.RWMutex
	side string
}

func newListener(name string) *listener {
	return &listener{name: name, side: name}
}

func (l *listener) Side() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.side
}

func (l *listener) SetSide(side string) {
	l.mu.Lock()
	l.side = side
	l.mu.Unlock()
}

// requestCounter makes requestId values unique across the process.
var requestCounter atomic.Uint64

// newHandler returns the HTTP handler for one listener. logger may be nil.
func newHandler(l *listener, logger *log.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		scenarioName := "-"
		side := l.Side()

		if r.URL.Path == "/__mock" || strings.HasPrefix(r.URL.Path, adminPrefix) {
			scenarioName = "admin"
			handleAdmin(rec, r, l)
		} else {
			scenarioName = strings.ToLower(strings.TrimSpace(r.Header.Get(headerScenario)))
			if scenarioName == "" {
				scenarioName = "same"
			}
			rec.Header().Set(headerSide, side)
			if fn, ok := scenarios[scenarioName]; ok {
				fn(rec, r, side)
			} else {
				writeJSON(rec, http.StatusBadRequest, map[string]any{
					"error":           fmt.Sprintf("unknown scenario %q", scenarioName),
					"valid_scenarios": scenarioNames(),
				})
			}
		}

		if logger != nil {
			status := strconv.Itoa(rec.status)
			if !rec.wroteHeader && r.Context().Err() != nil {
				status = "canceled" // client gave up (e.g. runner timeout) before we answered
			}
			logger.Printf("listener=%s side=%s method=%s path=%s scenario=%s status=%s",
				l.name, side, r.Method, r.URL.Path, scenarioName, status)
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (s *statusRecorder) WriteHeader(code int) {
	if !s.wroteHeader {
		s.status = code
		s.wroteHeader = true
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	return s.ResponseWriter.Write(b)
}

// ---------- admin ----------

func handleAdmin(w http.ResponseWriter, r *http.Request, l *listener) {
	switch strings.TrimPrefix(r.URL.Path, "/__mock") {
	case "/health":
		if r.Method != http.MethodGet {
			methodNotAllowed(w, http.MethodGet)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "listener": l.name, "side": l.Side()})
	case "/side":
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, http.StatusOK, map[string]any{"listener": l.name, "side": l.Side()})
		case http.MethodPut:
			value := r.URL.Query().Get("side")
			if value == "" {
				data, err := io.ReadAll(io.LimitReader(r.Body, 64))
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
					return
				}
				value = string(data)
			}
			value = strings.ToUpper(strings.TrimSpace(value))
			if value != "A" && value != "B" {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"error": `side must be "A" or "B" (request body or ?side=)`,
				})
				return
			}
			previous := l.Side()
			l.SetSide(value)
			writeJSON(w, http.StatusOK, map[string]any{"listener": l.name, "side": value, "previous": previous})
		default:
			methodNotAllowed(w, http.MethodGet+", "+http.MethodPut)
		}
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":     "unknown admin endpoint",
			"endpoints": []string{"GET /__mock/health", "GET /__mock/side", "PUT /__mock/side"},
		})
	}
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
}

// ---------- scenarios ----------

type product struct {
	ID       int     `json:"id"`
	Name     string  `json:"name"`
	Price    float64 `json:"price"`
	Currency string  `json:"currency"`
}

type baseResponse struct {
	Scenario string `json:"scenario"`
	Method   string `json:"method"`
	Path     string `json:"path"`
}

func base(r *http.Request, name string) baseResponse {
	return baseResponse{Scenario: name, Method: r.Method, Path: r.URL.Path}
}

func defaultProduct() product {
	return product{ID: 42, Name: "Widget", Price: 19.99, Currency: "USD"}
}

func scenarioSame(w http.ResponseWriter, r *http.Request, side string) {
	writeJSON(w, http.StatusOK, struct {
		baseResponse
		Product product `json:"product"`
	}{base(r, "same"), defaultProduct()})
}

func scenarioBody(w http.ResponseWriter, r *http.Request, side string) {
	p := defaultProduct()
	if side == "B" {
		p.Price = 24.99
		writeJSON(w, http.StatusOK, struct {
			baseResponse
			Product product `json:"product"`
			Stock   int     `json:"stock"`
		}{base(r, "body"), p, 7})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		baseResponse
		Product product `json:"product"`
	}{base(r, "body"), p})
}

func scenarioIgnored(w http.ResponseWriter, r *http.Request, side string) {
	n := requestCounter.Add(1)
	writeJSON(w, http.StatusOK, struct {
		baseResponse
		Product   product `json:"product"`
		Timestamp string  `json:"timestamp"`
		RequestID string  `json:"requestId"`
	}{
		base(r, "ignored"),
		defaultProduct(),
		time.Now().UTC().Format(time.RFC3339Nano),
		fmt.Sprintf("req-%s-%06d", strings.ToLower(side), n),
	})
}

func scenarioStatus(w http.ResponseWriter, r *http.Request, side string) {
	code := http.StatusOK
	if side == "B" {
		code = http.StatusInternalServerError
	}
	writeJSON(w, code, struct {
		baseResponse
		Product product `json:"product"`
	}{base(r, "status"), defaultProduct()})
}

type item struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func scenarioArray(w http.ResponseWriter, r *http.Request, side string) {
	items := []item{{1, "alpha"}, {2, "beta"}, {3, "gamma"}}
	if side == "B" {
		items = append([]item{{0, "zero"}}, items...)
	}
	writeJSON(w, http.StatusOK, struct {
		baseResponse
		Items []item `json:"items"`
	}{base(r, "array"), items})
}

func scenarioText(w http.ResponseWriter, r *http.Request, side string) {
	version := "1.0.0"
	if side == "B" {
		version = "1.1.0"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, "scenario: text\nrequest: %s %s\nstatus: ok\nversion: %s\n", r.Method, r.URL.Path, version)
}

func scenarioSlow(w http.ResponseWriter, r *http.Request, side string) {
	delay := 0
	if side == "B" {
		delay = intHeader(r, headerDelayMs, defaultDelayMs, 0, maxDelayMs)
		select {
		case <-time.After(time.Duration(delay) * time.Millisecond):
		case <-r.Context().Done():
			return
		}
	}
	// The body is identical on both sides; only latency differs.
	writeJSON(w, http.StatusOK, struct {
		baseResponse
		Product product `json:"product"`
	}{base(r, "slow"), defaultProduct()})
}

// scenarioLarge returns a JSON body of roughly X-Mock-Size-Bytes bytes. The
// only difference between sides is the final "tail" field, so it sits beyond
// a 1 MiB truncation point when the body is larger than that.
func scenarioLarge(w http.ResponseWriter, r *http.Request, side string) {
	size := intHeader(r, headerSizeBytes, defaultSizeBytes, 0, maxSizeBytes)
	head, _ := json.Marshal(base(r, "large"))
	// head is `{...}`; we append `,"padding":"<x...>","tail":"A"}`.
	prefix := string(head[:len(head)-1]) + `,"padding":"`
	suffix := `","tail":"` + side + `"}`
	pad := size - len(prefix) - len(suffix)
	if pad < 0 {
		pad = 0
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(prefix)+pad+len(suffix)))
	w.WriteHeader(http.StatusOK)
	io.WriteString(w, prefix)
	chunk := strings.Repeat("x", 32*1024)
	for pad > 0 {
		n := len(chunk)
		if pad < n {
			n = pad
		}
		if _, err := io.WriteString(w, chunk[:n]); err != nil {
			return
		}
		pad -= n
	}
	io.WriteString(w, suffix)
}

// ---------- helpers ----------

func intHeader(r *http.Request, name string, def, min, max int) int {
	raw := strings.TrimSpace(r.Header.Get(name))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}
