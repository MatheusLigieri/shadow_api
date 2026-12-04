package diff

import (
	"encoding/json"
	"testing"
)

func resp(status int, headers map[string]string, body string) Response {
	return Response{StatusCode: status, Headers: headers, Body: body}
}

func TestCompare_allSame(t *testing.T) {
	h := map[string]string{"Content-Type": "application/json"}
	c := Compare(resp(200, h, `{"a":1}`), resp(200, h, `{"a":1}`), nil, DefaultIgnoreHeaders)
	if !c.Passed || !c.StatusMatch || !c.HeadersMatch || !c.BodyMatch {
		t.Fatalf("expected everything to match, got %+v", c)
	}
	if c.Summary != "no changes" || c.HeaderChangesJSON != "[]" {
		t.Fatalf("unexpected summary/header changes: %+v", c)
	}
}

func TestCompare_statusDiffFails(t *testing.T) {
	c := Compare(resp(200, nil, `{"a":1}`), resp(500, nil, `{"a":1}`), nil, nil)
	if c.Passed || c.StatusMatch || !c.BodyMatch {
		t.Fatalf("expected a status-only failure, got %+v", c)
	}
	if c.Summary != "status 200 -> 500" {
		t.Fatalf("unexpected summary %q", c.Summary)
	}
}

func TestCompare_headerDiffIsInformational(t *testing.T) {
	c := Compare(
		resp(200, map[string]string{"X-Version": "1"}, `{}`),
		resp(200, map[string]string{"X-Version": "2"}, `{}`),
		nil, nil,
	)
	if !c.Passed || c.HeadersMatch {
		t.Fatalf("expected passed with a header diff, got %+v", c)
	}
	if c.Summary != "1 header change(s)" {
		t.Fatalf("unexpected summary %q", c.Summary)
	}
}

func TestCompare_summaryListsEveryPart(t *testing.T) {
	c := Compare(
		resp(200, map[string]string{"X-A": "1"}, `{"a":1}`),
		resp(404, map[string]string{"X-A": "2"}, `{"a":2}`),
		nil, nil,
	)
	if c.Summary != "status 200 -> 404; 1 change(s); 1 header change(s)" {
		t.Fatalf("unexpected summary %q", c.Summary)
	}
}

func TestCompareHeaders_ignoresAndCaseInsensitive(t *testing.T) {
	before := map[string]string{"content-type": "application/json", "Date": "Mon", "X-Only-A": "a", "X-Same": "s"}
	after := map[string]string{"Content-Type": "text/plain", "date": "Tue", "X-Only-B": "b", "x-same": "s"}
	changes := CompareHeaders(before, after, DefaultIgnoreHeaders)

	got, _ := json.Marshal(changes)
	want := `[{"name":"Content-Type","before":"application/json","after":"text/plain"},` +
		`{"name":"X-Only-A","before":"a","after":null},` +
		`{"name":"X-Only-B","before":null,"after":"b"}]`
	if string(got) != want {
		t.Fatalf("header changes:\n got %s\nwant %s", got, want)
	}
}

func TestCompareHeaders_customIgnoreList(t *testing.T) {
	changes := CompareHeaders(
		map[string]string{"X-Mock-Side": "A", "Date": "Mon"},
		map[string]string{"X-Mock-Side": "B", "Date": "Tue"},
		[]string{"x-mock-side"},
	)
	if len(changes) != 1 || changes[0].Name != "Date" {
		t.Fatalf("expected only Date to differ when the list replaces the default, got %+v", changes)
	}
}

func TestCompareBodies_deterministicOrder(t *testing.T) {
	before := `{"z":1,"m":{"b":1,"a":1},"a":1}`
	after := `{"z":2,"m":{"b":2,"a":2},"a":2}`
	want := `[{"path":"$.a","before":1,"after":2},{"path":"$.m.a","before":1,"after":2},{"path":"$.m.b","before":1,"after":2},{"path":"$.z","before":1,"after":2}]`
	for i := 0; i < 20; i++ {
		if got := CompareBodies(before, after, nil).DiffJSON; got != want {
			t.Fatalf("run %d: got %s, want %s", i, got, want)
		}
	}
}
