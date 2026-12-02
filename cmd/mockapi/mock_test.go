package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type response struct {
	status int
	header http.Header
	body   []byte
}

func do(t *testing.T, h http.Handler, method, path string, headers map[string]string, body string) response {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return response{status: rec.Code, header: rec.Header(), body: rec.Body.Bytes()}
}

func decode(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", truncate(data), err)
	}
	return m
}

func truncate(b []byte) string {
	if len(b) > 200 {
		return string(b[:200]) + "..."
	}
	return string(b)
}

// pair runs the same request against side A and side B handlers.
func pair(t *testing.T, scenarioName string, extra map[string]string) (a, b response) {
	t.Helper()
	hA := newHandler(newListener("A"), nil)
	hB := newHandler(newListener("B"), nil)
	headers := map[string]string{}
	if scenarioName != "" {
		headers[headerScenario] = scenarioName
	}
	for k, v := range extra {
		headers[k] = v
	}
	a = do(t, hA, http.MethodGet, "/v1/products/42", headers, "")
	b = do(t, hB, http.MethodGet, "/v1/products/42", headers, "")
	if got := a.header.Get(headerSide); got != "A" {
		t.Errorf("side A header = %q", got)
	}
	if got := b.header.Get(headerSide); got != "B" {
		t.Errorf("side B header = %q", got)
	}
	return a, b
}

func TestSame(t *testing.T) {
	for _, name := range []string{"", "same", "SAME"} {
		a, b := pair(t, name, nil)
		if a.status != 200 || b.status != 200 {
			t.Fatalf("%q: status %d/%d", name, a.status, b.status)
		}
		if !bytes.Equal(a.body, b.body) {
			t.Fatalf("%q: bodies differ:\nA=%s\nB=%s", name, a.body, b.body)
		}
		m := decode(t, a.body)
		if m["scenario"] != "same" || m["method"] != "GET" || m["path"] != "/v1/products/42" {
			t.Fatalf("%q: unexpected echo: %v", name, m)
		}
		if _, ok := m["timestamp"]; ok {
			t.Fatalf("same must not include timestamp")
		}
	}
}

func TestBody(t *testing.T) {
	a, b := pair(t, "body", nil)
	if a.status != 200 || b.status != 200 {
		t.Fatalf("status %d/%d", a.status, b.status)
	}
	ma, mb := decode(t, a.body), decode(t, b.body)
	pa := ma["product"].(map[string]any)
	pb := mb["product"].(map[string]any)
	if pa["price"] != 19.99 || pb["price"] != 24.99 {
		t.Fatalf("prices: A=%v B=%v", pa["price"], pb["price"])
	}
	if _, ok := ma["stock"]; ok {
		t.Fatal("A must not have stock")
	}
	if mb["stock"] != float64(7) {
		t.Fatalf("B stock = %v", mb["stock"])
	}
}

func TestIgnored(t *testing.T) {
	a, b := pair(t, "ignored", nil)
	if a.status != 200 || b.status != 200 {
		t.Fatalf("status %d/%d", a.status, b.status)
	}
	ma, mb := decode(t, a.body), decode(t, b.body)
	if ma["requestId"] == mb["requestId"] {
		t.Fatalf("requestId should differ: %v", ma["requestId"])
	}
	if _, err := time.Parse(time.RFC3339Nano, ma["timestamp"].(string)); err != nil {
		t.Fatalf("bad timestamp: %v", err)
	}
	for _, m := range []map[string]any{ma, mb} {
		delete(m, "timestamp")
		delete(m, "requestId")
	}
	ja, _ := json.Marshal(ma)
	jb, _ := json.Marshal(mb)
	if !bytes.Equal(ja, jb) {
		t.Fatalf("bodies differ beyond ignored fields:\nA=%s\nB=%s", ja, jb)
	}
}

func TestStatus(t *testing.T) {
	a, b := pair(t, "status", nil)
	if a.status != 200 || b.status != 500 {
		t.Fatalf("status %d/%d, want 200/500", a.status, b.status)
	}
	if !bytes.Equal(a.body, b.body) {
		t.Fatalf("bodies should be identical")
	}
}

func TestArray(t *testing.T) {
	a, b := pair(t, "array", nil)
	ia := decode(t, a.body)["items"].([]any)
	ib := decode(t, b.body)["items"].([]any)
	if len(ia) != 3 || len(ib) != 4 {
		t.Fatalf("lengths %d/%d", len(ia), len(ib))
	}
	if ib[0].(map[string]any)["id"] != float64(0) {
		t.Fatalf("B[0] = %v", ib[0])
	}
	for i := range ia {
		ja, _ := json.Marshal(ia[i])
		jb, _ := json.Marshal(ib[i+1])
		if !bytes.Equal(ja, jb) {
			t.Fatalf("A[%d]=%s B[%d]=%s", i, ja, i+1, jb)
		}
	}
}

func TestText(t *testing.T) {
	a, b := pair(t, "text", nil)
	for _, r := range []response{a, b} {
		if r.status != 200 {
			t.Fatalf("status %d", r.status)
		}
		if ct := r.header.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
			t.Fatalf("content-type %q", ct)
		}
		if json.Valid(r.body) {
			t.Fatal("text body must not be JSON")
		}
		if !strings.Contains(string(r.body), "GET /v1/products/42") {
			t.Fatalf("missing echo: %q", r.body)
		}
	}
	if bytes.Equal(a.body, b.body) {
		t.Fatal("text bodies should differ")
	}
}

func TestSlow(t *testing.T) {
	hA := newHandler(newListener("A"), nil)
	hB := newHandler(newListener("B"), nil)
	h := map[string]string{headerScenario: "slow", headerDelayMs: "80"}

	start := time.Now()
	a := do(t, hA, http.MethodGet, "/x", h, "")
	durA := time.Since(start)
	start = time.Now()
	b := do(t, hB, http.MethodGet, "/x", h, "")
	durB := time.Since(start)

	if a.status != 200 || b.status != 200 {
		t.Fatalf("status %d/%d", a.status, b.status)
	}
	if !bytes.Equal(a.body, b.body) {
		t.Fatal("slow bodies should be identical")
	}
	if durB < 80*time.Millisecond {
		t.Fatalf("B answered in %v, want >= 80ms", durB)
	}
	if durA > 50*time.Millisecond {
		t.Fatalf("A answered in %v, should be fast", durA)
	}
}

func TestSlowCanceledIsLogged(t *testing.T) {
	var buf bytes.Buffer
	h := newHandler(newListener("B"), log.New(&buf, "", 0))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	req := httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx)
	req.Header.Set(headerScenario, "slow")
	req.Header.Set(headerDelayMs, "5000")
	start := time.Now()
	h.ServeHTTP(httptest.NewRecorder(), req)
	if time.Since(start) > time.Second {
		t.Fatal("slow handler should stop when the client goes away")
	}
	if !strings.Contains(buf.String(), "status=canceled") {
		t.Fatalf("log = %q", buf.String())
	}
}

func TestLogLine(t *testing.T) {
	var buf bytes.Buffer
	h := newHandler(newListener("A"), log.New(&buf, "", 0))
	do(t, h, http.MethodGet, "/v1/x", map[string]string{headerScenario: "status"}, "")
	want := "listener=A side=A method=GET path=/v1/x scenario=status status=200\n"
	if buf.String() != want {
		t.Fatalf("log = %q, want %q", buf.String(), want)
	}
}

func TestDelayAndSizeClamp(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := intHeader(r, headerDelayMs, defaultDelayMs, 0, maxDelayMs); got != defaultDelayMs {
		t.Fatalf("default delay = %d", got)
	}
	r.Header.Set(headerDelayMs, "999999")
	if got := intHeader(r, headerDelayMs, defaultDelayMs, 0, maxDelayMs); got != maxDelayMs {
		t.Fatalf("capped delay = %d", got)
	}
	r.Header.Set(headerDelayMs, "nope")
	if got := intHeader(r, headerDelayMs, defaultDelayMs, 0, maxDelayMs); got != defaultDelayMs {
		t.Fatalf("invalid delay = %d", got)
	}
	r.Header.Set(headerSizeBytes, strconv.Itoa(maxSizeBytes*4))
	if got := intHeader(r, headerSizeBytes, defaultSizeBytes, 0, maxSizeBytes); got != maxSizeBytes {
		t.Fatalf("capped size = %d", got)
	}
}

func TestLarge(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		a, b := pair(t, "large", nil)
		for side, r := range map[string]response{"A": a, "B": b} {
			if r.status != 200 {
				t.Fatalf("%s status %d", side, r.status)
			}
			if len(r.body) != defaultSizeBytes {
				t.Fatalf("%s size %d, want %d", side, len(r.body), defaultSizeBytes)
			}
			if len(r.body) <= 1<<20 {
				t.Fatalf("%s body must exceed 1 MiB", side)
			}
			m := decode(t, r.body)
			if m["tail"] != side || m["path"] != "/v1/products/42" {
				t.Fatalf("%s tail=%v path=%v", side, m["tail"], m["path"])
			}
		}
		// Identical up to the 1 MiB truncation point, different after it.
		if !bytes.Equal(a.body[:1<<20], b.body[:1<<20]) {
			t.Fatal("first 1 MiB should be identical")
		}
		if bytes.Equal(a.body, b.body) {
			t.Fatal("full bodies should differ")
		}
	})
	t.Run("custom size", func(t *testing.T) {
		a, _ := pair(t, "large", map[string]string{headerSizeBytes: "5000"})
		if len(a.body) != 5000 {
			t.Fatalf("size %d", len(a.body))
		}
		decode(t, a.body)
	})
}

func TestUnknownScenario(t *testing.T) {
	a, b := pair(t, "nope", nil)
	for _, r := range []response{a, b} {
		if r.status != http.StatusBadRequest {
			t.Fatalf("status %d", r.status)
		}
		m := decode(t, r.body)
		if !strings.Contains(m["error"].(string), "nope") {
			t.Fatalf("error = %v", m["error"])
		}
		valid := m["valid_scenarios"].([]any)
		if len(valid) != len(scenarios) {
			t.Fatalf("valid_scenarios = %v", valid)
		}
	}
}

func TestPostEchoesMethod(t *testing.T) {
	h := newHandler(newListener("A"), nil)
	r := do(t, h, http.MethodPost, "/orders", nil, `{"x":1}`)
	m := decode(t, r.body)
	if m["method"] != "POST" || m["path"] != "/orders" {
		t.Fatalf("echo = %v", m)
	}
}

func TestSideSwitch(t *testing.T) {
	l := newListener("A")
	h := newHandler(l, nil)
	bodyHeaders := map[string]string{headerScenario: "body"}

	before := do(t, h, http.MethodGet, "/p", bodyHeaders, "")
	if decode(t, before.body)["product"].(map[string]any)["price"] != 19.99 {
		t.Fatalf("expected A payload before switch: %s", before.body)
	}

	r := do(t, h, http.MethodGet, "/__mock/side", nil, "")
	if r.status != 200 || decode(t, r.body)["side"] != "A" {
		t.Fatalf("GET side = %d %s", r.status, r.body)
	}

	r = do(t, h, http.MethodPut, "/__mock/side", nil, " b\n")
	if r.status != 200 {
		t.Fatalf("PUT side = %d %s", r.status, r.body)
	}
	m := decode(t, r.body)
	if m["side"] != "B" || m["previous"] != "A" || m["listener"] != "A" {
		t.Fatalf("PUT response = %v", m)
	}

	after := do(t, h, http.MethodGet, "/p", bodyHeaders, "")
	if after.header.Get(headerSide) != "B" {
		t.Fatalf("side header after switch = %q", after.header.Get(headerSide))
	}
	if decode(t, after.body)["product"].(map[string]any)["price"] != 24.99 {
		t.Fatalf("expected B payload after switch: %s", after.body)
	}

	// Query parameter form switches back.
	r = do(t, h, http.MethodPut, "/__mock/side?side=A", nil, "")
	if r.status != 200 || l.Side() != "A" {
		t.Fatalf("PUT ?side=A = %d %s", r.status, r.body)
	}

	// Invalid values are rejected and do not change state.
	r = do(t, h, http.MethodPut, "/__mock/side", nil, "C")
	if r.status != http.StatusBadRequest || l.Side() != "A" {
		t.Fatalf("PUT C = %d side=%s", r.status, l.Side())
	}

	r = do(t, h, http.MethodDelete, "/__mock/side", nil, "")
	if r.status != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE side = %d", r.status)
	}

	// The other listener is unaffected.
	other := newListener("B")
	if other.Side() != "B" {
		t.Fatal("listener state must be independent")
	}
}

func TestAdminHealthAndUnknown(t *testing.T) {
	h := newHandler(newListener("B"), nil)
	r := do(t, h, http.MethodGet, "/__mock/health", nil, "")
	m := decode(t, r.body)
	if r.status != 200 || m["status"] != "ok" || m["listener"] != "B" || m["side"] != "B" {
		t.Fatalf("health = %d %v", r.status, m)
	}
	// Admin paths ignore the scenario header.
	r = do(t, h, http.MethodGet, "/__mock/nope", map[string]string{headerScenario: "body"}, "")
	if r.status != http.StatusNotFound {
		t.Fatalf("unknown admin = %d", r.status)
	}
}

func TestConcurrentSideSwitch(t *testing.T) {
	l := newListener("A")
	h := newHandler(l, nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			side := "A"
			if i%2 == 0 {
				side = "B"
			}
			do(t, h, http.MethodPut, "/__mock/side", nil, side)
		}(i)
		go func() {
			defer wg.Done()
			r := do(t, h, http.MethodGet, "/x", map[string]string{headerScenario: "body"}, "")
			if r.status != 200 {
				t.Errorf("status %d", r.status)
			}
		}()
	}
	wg.Wait()
}
