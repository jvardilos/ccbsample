package main

import (
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jvardilos/ccbapi"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// recordingCaller replies with the given bodies in order, repeating the last
// one once they run out, and records the queries it was asked for.
func recordingCaller(requested *[]string, bodies ...string) caller {
	n := 0
	return func(method, query string, t *ccbapi.Token, c *ccbapi.Credentials) ([]byte, error) {
		if requested != nil {
			*requested = append(*requested, query)
		}

		body := bodies[len(bodies)-1]
		if n < len(bodies) {
			body = bodies[n]
		}
		n++

		return []byte(body), nil
	}
}

func TestEventSearchQuery_Filters(t *testing.T) {
	s := EventSearch{
		AttendanceGroupingIDs: []int{4, 7},
		Name:                  "Sunday Service",
		RangeType:             RangeFuture,
		CampusIDs:             []int{1},
		Page:                  2,
		PerPage:               50,
	}

	path, rawQuery, found := strings.Cut(s.query(), "?")
	if !found || path != "events/search" {
		t.Fatalf("expected events/search path with query, got: %q", s.query())
	}

	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		t.Fatalf("parsing query: %v", err)
	}

	// Brackets are required: CCB reads an unbracketed ID parameter as a
	// scalar and 412s, whatever its spec says.
	if scalar, bracketed := q["attendance_grouping_ids"], q["attendance_grouping_ids[]"]; len(scalar) != 0 {
		t.Errorf("expected no unbracketed attendance_grouping_ids, got: %v", scalar)
	} else if len(bracketed) != 2 || bracketed[0] != "4" || bracketed[1] != "7" {
		t.Errorf("expected attendance_grouping_ids[] 4 and 7, got: %v", bracketed)
	}
	if campuses := q["campus_ids[]"]; len(campuses) != 1 || campuses[0] != "1" {
		t.Errorf("expected campus_ids[] 1, got: %v", campuses)
	}
	if q.Get("name") != "Sunday Service" {
		t.Fatalf("expected name filter, got: %q", q.Get("name"))
	}
	if q.Get("range_type") != "FUTURE" {
		t.Fatalf("expected FUTURE range, got: %q", q.Get("range_type"))
	}
	if q.Get("page") != "2" || q.Get("per_page") != "50" {
		t.Fatalf("expected page 2 per_page 50, got: %q %q", q.Get("page"), q.Get("per_page"))
	}
}

func TestEventSearchQuery_Empty(t *testing.T) {
	if q := (EventSearch{}).query(); q != "events/search" {
		t.Fatalf("expected bare path for empty search, got: %q", q)
	}
}

func TestSearchEvents_Success(t *testing.T) {
	var requested []string
	call := recordingCaller(&requested, `[{"id":12,"name":"Sunday Service","campus_id":1,"group":{"id":3,"name":"Worship"}}]`)

	events, err := searchEvents(call, &ccbapi.Token{}, &ccbapi.Credentials{}, EventSearch{AttendanceGroupingIDs: []int{4}})
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	if len(events) != 1 || events[0].ID != 12 || events[0].Name != "Sunday Service" {
		t.Fatalf("unexpected events: %+v", events)
	}
	if events[0].Group.ID != 3 || events[0].Group.Name != "Worship" {
		t.Fatalf("unexpected event group: %+v", events[0].Group)
	}
	if len(requested) != 1 || !strings.Contains(requested[0], "attendance_grouping_ids%5B%5D=4") {
		t.Fatalf("expected grouping filter in request, got: %v", requested)
	}
}

func TestSearchEvents_BadJSON(t *testing.T) {
	call := recordingCaller(nil, `not json`)

	if _, err := searchEvents(call, &ccbapi.Token{}, &ccbapi.Credentials{}, EventSearch{}); err == nil {
		t.Fatal("expected decode error, got nil")
	}
}

func TestSearchEvents_CallError(t *testing.T) {
	call := func(method, query string, t *ccbapi.Token, c *ccbapi.Credentials) ([]byte, error) {
		return nil, errors.New("request failed")
	}

	_, err := searchEvents(call, &ccbapi.Token{}, &ccbapi.Credentials{}, EventSearch{})
	if err == nil || err.Error() != "request failed" {
		t.Fatalf("expected request error, got: %v", err)
	}
}

func TestSearchAllEvents_PagesUntilShortPage(t *testing.T) {
	var full strings.Builder
	full.WriteString("[")
	for i := range eventSearchPageSize {
		if i > 0 {
			full.WriteString(",")
		}
		full.WriteString(`{"id":1}`)
	}
	full.WriteString("]")

	var requested []string
	call := recordingCaller(&requested, full.String(), `[{"id":2}]`)

	events, err := searchAllEvents(call, &ccbapi.Token{}, &ccbapi.Credentials{}, discardLogger(), EventSearch{AttendanceGroupingIDs: []int{4}})
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	if len(events) != eventSearchPageSize+1 {
		t.Fatalf("expected %d events, got %d", eventSearchPageSize+1, len(events))
	}
	if len(requested) != 2 {
		t.Fatalf("expected 2 pages fetched, got %d: %v", len(requested), requested)
	}
	if !strings.Contains(requested[1], "page=2") {
		t.Fatalf("expected second request for page 2, got: %s", requested[1])
	}
}

func TestSearchAllEvents_StopsOnEmptyFirstPage(t *testing.T) {
	var requested []string
	call := recordingCaller(&requested, `[]`)

	events, err := searchAllEvents(call, &ccbapi.Token{}, &ccbapi.Credentials{}, discardLogger(), EventSearch{})
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	if len(events) != 0 {
		t.Fatalf("expected no events, got: %+v", events)
	}
	if len(requested) != 1 {
		t.Fatalf("expected a single request, got %d", len(requested))
	}
}

func TestAttendanceGroupingByName_CaseInsensitive(t *testing.T) {
	call := recordingCaller(nil, `[{"id":4,"name":"Weekend Services"},{"id":7,"name":"Youth"}]`)

	g, err := attendanceGroupingByName(call, &ccbapi.Token{}, &ccbapi.Credentials{}, "weekend services")
	if err != nil {
		t.Fatalf("expected match, got: %v", err)
	}
	if g.ID != 4 {
		t.Fatalf("expected grouping 4, got: %+v", g)
	}
}

func TestAttendanceGroupingByName_NotFound(t *testing.T) {
	call := recordingCaller(nil, `[{"id":4,"name":"Weekend Services"}]`)

	_, err := attendanceGroupingByName(call, &ccbapi.Token{}, &ccbapi.Credentials{}, "Missing")
	if err == nil || err.Error() != `no attendance grouping named "Missing"` {
		t.Fatalf("expected not-found error, got: %v", err)
	}
}

func TestEventsByAttendanceGrouping(t *testing.T) {
	var requested []string
	call := recordingCaller(&requested,
		`[{"id":4,"name":"Weekend Services"},{"id":7,"name":"Youth"}]`,
		`[{"id":12,"name":"Sunday Service"}]`,
		`[]`,
	)

	byGrouping, err := eventsByAttendanceGrouping(call, &ccbapi.Token{}, &ccbapi.Credentials{}, discardLogger(), EventSearch{RangeType: RangeFuture})
	if err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	if len(byGrouping) != 2 {
		t.Fatalf("expected both groupings keyed, got: %+v", byGrouping)
	}
	if events := byGrouping[AttendanceGrouping{ID: 4, Name: "Weekend Services"}]; len(events) != 1 || events[0].ID != 12 {
		t.Fatalf("unexpected weekend events: %+v", events)
	}
	if events := byGrouping[AttendanceGrouping{ID: 7, Name: "Youth"}]; len(events) != 0 {
		t.Fatalf("expected youth grouping present but empty, got: %+v", events)
	}

	// One groupings lookup plus one search per grouping, each carrying its
	// own grouping filter and the caller's other filters.
	if len(requested) != 3 {
		t.Fatalf("expected 3 requests, got %d: %v", len(requested), requested)
	}
	for _, q := range requested[1:] {
		if !strings.Contains(q, "range_type=FUTURE") {
			t.Fatalf("expected caller filters preserved, got: %s", q)
		}
	}
	if !strings.Contains(requested[1], "attendance_grouping_ids%5B%5D=4") ||
		!strings.Contains(requested[2], "attendance_grouping_ids%5B%5D=7") {
		t.Fatalf("expected per-grouping filters, got: %v", requested[1:])
	}
}

func TestAttendanceGroupingReportCSV(t *testing.T) {
	call := recordingCaller(nil,
		// Groupings come back unsorted, and Youth has no events.
		`[{"id":7,"name":"Youth"},{"id":4,"name":"Weekend Services"}]`,
		`[]`,
		`[{"id":12,"name":"Sunday Service","start":"2026-03-08T09:00:00Z"},
		  {"id":11,"name":"Saturday Night","start":"2026-03-07T18:00:00Z"}]`,
	)

	path := filepath.Join(t.TempDir(), "attendance_groupings.csv")
	if err := attendanceGroupingReportCSV(call, &ccbapi.Token{}, &ccbapi.Credentials{}, discardLogger(), EventSearch{}, path); err != nil {
		t.Fatalf("expected success, got: %v", err)
	}

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("opening report: %v", err)
	}
	defer f.Close()

	rows, err := csv.NewReader(f).ReadAll()
	if err != nil {
		t.Fatalf("reading report: %v", err)
	}

	want := [][]string{
		{"grouping_id", "grouping", "event_id", "event", "start"},
		// Groupings sorted by name, events by start date within a grouping.
		{"4", "Weekend Services", "11", "Saturday Night", "2026-03-07T18:00:00Z"},
		{"4", "Weekend Services", "12", "Sunday Service", "2026-03-08T09:00:00Z"},
		// An empty grouping still gets a row.
		{"7", "Youth", "", "", ""},
	}

	if len(rows) != len(want) {
		t.Fatalf("expected %d rows, got %d: %v", len(want), len(rows), rows)
	}
	for i, row := range want {
		if strings.Join(rows[i], ",") != strings.Join(row, ",") {
			t.Errorf("row %d: expected %v, got %v", i, row, rows[i])
		}
	}
}

func TestAttendanceGroupingReportCSV_SearchError(t *testing.T) {
	call := func(method, query string, t *ccbapi.Token, c *ccbapi.Credentials) ([]byte, error) {
		return nil, errors.New("request failed")
	}

	path := filepath.Join(t.TempDir(), "attendance_groupings.csv")
	if err := attendanceGroupingReportCSV(call, &ccbapi.Token{}, &ccbapi.Credentials{}, discardLogger(), EventSearch{}, path); err == nil {
		t.Fatal("expected error, got nil")
	}

	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("expected no report file on failure")
	}
}
