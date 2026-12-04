package diff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// DefaultIgnoreHeaders are skipped when comparing headers unless the config
// sets its own list: Date changes on every call and Content-Length is already
// reported as delta_bytes.
var DefaultIgnoreHeaders = []string{"Date", "Content-Length"}

// Response is one side of a comparison.
type Response struct {
	StatusCode int
	Headers    map[string]string
	Body       string
}

// HeaderChange is a header that differs between the sides. A nil value means
// the header is missing on that side.
type HeaderChange struct {
	Name   string  `json:"name"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

// Comparison is the result of comparing two responses part by part.
type Comparison struct {
	StatusMatch       bool
	HeadersMatch      bool
	BodyMatch         bool
	Passed            bool // body and status match; headers are informational
	DiffJSON          string
	HeaderChangesJSON string
	Summary           string
}

// Compare compares status code, headers and body of two responses.
func Compare(before, after Response, ignoreJSONPaths, ignoreHeaders []string) Comparison {
	body := CompareBodies(before.Body, after.Body, ignoreJSONPaths)
	headerChanges := CompareHeaders(before.Headers, after.Headers, ignoreHeaders)
	headersJSON, _ := json.Marshal(headerChanges)

	c := Comparison{
		StatusMatch:       before.StatusCode == after.StatusCode,
		HeadersMatch:      len(headerChanges) == 0,
		BodyMatch:         body.Passed,
		DiffJSON:          body.DiffJSON,
		HeaderChangesJSON: string(headersJSON),
	}
	c.Passed = c.StatusMatch && c.BodyMatch

	var parts []string
	if !c.StatusMatch {
		parts = append(parts, fmt.Sprintf("status %d -> %d", before.StatusCode, after.StatusCode))
	}
	if !c.BodyMatch {
		parts = append(parts, body.Summary)
	}
	if !c.HeadersMatch {
		parts = append(parts, fmt.Sprintf("%d header change(s)", len(headerChanges)))
	}
	c.Summary = "no changes"
	if len(parts) > 0 {
		c.Summary = strings.Join(parts, "; ")
	}
	return c
}

// CompareHeaders returns the headers that differ, sorted by name. Names are
// compared case-insensitively; names in ignore are skipped.
func CompareHeaders(before, after map[string]string, ignore []string) []HeaderChange {
	skip := make(map[string]bool, len(ignore))
	for _, name := range ignore {
		skip[http.CanonicalHeaderKey(strings.TrimSpace(name))] = true
	}
	canon := func(h map[string]string) map[string]string {
		out := make(map[string]string, len(h))
		for k, v := range h {
			if k = http.CanonicalHeaderKey(k); !skip[k] {
				out[k] = v
			}
		}
		return out
	}
	a, b := canon(before), canon(after)

	names := make([]string, 0, len(a)+len(b))
	for k := range a {
		names = append(names, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			names = append(names, k)
		}
	}
	sort.Strings(names)

	changes := make([]HeaderChange, 0)
	for _, name := range names {
		va, okA := a[name]
		vb, okB := b[name]
		if okA && okB && va == vb {
			continue
		}
		c := HeaderChange{Name: name}
		if okA {
			c.Before = &va
		}
		if okB {
			c.After = &vb
		}
		changes = append(changes, c)
	}
	return changes
}

// FlattenHeaders turns response headers into name -> value, joining repeated
// values with ", ".
func FlattenHeaders(h http.Header) map[string]string {
	out := make(map[string]string, len(h))
	for k, v := range h {
		out[http.CanonicalHeaderKey(k)] = strings.Join(v, ", ")
	}
	return out
}

type Change struct {
	Path   string `json:"path"`
	Before any    `json:"before"`
	After  any    `json:"after"`
}

type Result struct {
	Passed   bool
	DiffJSON string
	Summary  string
}

func CompareBodies(before string, after string, ignorePaths []string) Result {
	var a any
	var b any
	aErr := json.Unmarshal([]byte(before), &a)
	bErr := json.Unmarshal([]byte(after), &b)
	if aErr == nil && bErr == nil {
		applyIgnorePaths(a, ignorePaths)
		applyIgnorePaths(b, ignorePaths)
		changes := make([]Change, 0)
		diffJSON(a, b, "$", &changes)
		passed := len(changes) == 0
		payload, _ := json.Marshal(changes)
		summary := "no changes"
		if !passed {
			summary = fmt.Sprintf("%d change(s)", len(changes))
		}
		return Result{Passed: passed, DiffJSON: string(payload), Summary: summary}
	}

	if before == after {
		return Result{Passed: true, DiffJSON: "[]", Summary: "no changes"}
	}

	payload, _ := json.Marshal([]Change{{Path: "$.body", Before: before, After: after}})
	return Result{Passed: false, DiffJSON: string(payload), Summary: "body changed"}
}

func HashBody(body string) string {
	sha := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sha[:])
}

func applyIgnorePaths(obj any, paths []string) {
	for _, path := range paths {
		trim := strings.TrimSpace(path)
		if trim == "" {
			continue
		}
		trim = strings.TrimPrefix(trim, "$.")
		parts := strings.Split(trim, ".")
		removePath(obj, parts)
	}
}

func removePath(obj any, parts []string) {
	if len(parts) == 0 {
		return
	}

	m, ok := obj.(map[string]any)
	if !ok {
		return
	}

	if len(parts) == 1 {
		delete(m, parts[0])
		return
	}

	next, ok := m[parts[0]]
	if !ok {
		return
	}
	removePath(next, parts[1:])
}

func diffJSON(a any, b any, path string, changes *[]Change) {
	switch va := a.(type) {
	case map[string]any:
		vb, ok := b.(map[string]any)
		if !ok {
			*changes = append(*changes, Change{Path: path, Before: a, After: b})
			return
		}
		seen := map[string]struct{}{}
		for k := range va {
			seen[k] = struct{}{}
		}
		for k := range vb {
			seen[k] = struct{}{}
		}
		keys := make([]string, 0, len(seen))
		for k := range seen {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			np := path + "." + k
			diffJSON(va[k], vb[k], np, changes)
		}
	case []any:
		vb, ok := b.([]any)
		if !ok {
			*changes = append(*changes, Change{Path: path, Before: a, After: b})
			return
		}
		if len(va) != len(vb) {
			*changes = append(*changes, Change{Path: path + ".length", Before: len(va), After: len(vb)})
		}
		minLen := len(va)
		if len(vb) < minLen {
			minLen = len(vb)
		}
		for i := 0; i < minLen; i++ {
			np := fmt.Sprintf("%s[%d]", path, i)
			diffJSON(va[i], vb[i], np, changes)
		}
	default:
		if !valuesEqual(a, b) {
			*changes = append(*changes, Change{Path: path, Before: a, After: b})
		}
	}
}

func valuesEqual(a any, b any) bool {
	aj, _ := json.Marshal(a)
	bj, _ := json.Marshal(b)
	return string(aj) == string(bj)
}
