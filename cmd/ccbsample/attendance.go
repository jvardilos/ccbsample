package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/jvardilos/ccbapi"
)

// eventSearchPageSize is the per-page size used when paging through every
// matching event.
const eventSearchPageSize = 100

// EventRangeType filters an event search relative to the current date.
type EventRangeType string

const (
	RangeAll     EventRangeType = "ALL"
	RangePast    EventRangeType = "PAST"
	RangeCurrent EventRangeType = "CURRENT"
	RangeFuture  EventRangeType = "FUTURE"
)

// caller performs a CCB API request. It matches ccbapi.Call's signature and
// exists so this subsystem can be exercised without a live API.
type caller func(method, query string, t *ccbapi.Token, c *ccbapi.Credentials) ([]byte, error)

// AttendanceGrouping is a church-defined bucket (e.g. "Weekend Services",
// "Youth") that events are tallied under for attendance reporting.
type AttendanceGrouping struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

// Event is the subset of CCB's event search result relevant to attendance
// reporting.
type Event struct {
	ID                  int    `json:"id"`
	Name                string `json:"name"`
	CampusID            int    `json:"campus_id"`
	Start               string `json:"start"`
	End                 string `json:"end"`
	Recurs              bool   `json:"recurs"`
	EstimatedAttendance string `json:"estimated_attendance"`
	Group               struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
	} `json:"group"`
}

// EventSearch describes an event search. All filters are optional and
// combine with AND; zero-valued fields are omitted from the request.
type EventSearch struct {
	// AttendanceGroupingIDs limits results to events tallied under the
	// given attendance groupings.
	AttendanceGroupingIDs []int
	Name                  string
	RangeType             EventRangeType
	CampusIDs             []int
	GroupIDs              []int
	GroupTypeIDs          []int
	DepartmentIDs         []int
	EventIDs              []int

	// Page is 1-based. PerPage defaults to the server's own default when
	// left at zero.
	Page    int
	PerPage int
}

// query renders the search as a CCB query string.
//
// ID filters are sent as bracketed array parameters (`campus_ids[]=1`).
// CCB's OpenAPI spec declares them as exploded repeats (`campus_ids=1`),
// but the API rejects that form with a 412 and "does not match any of
// `null`, `non-empty-list<int>`" — it reads an unbracketed parameter as a
// scalar no matter how many times it repeats. Don't drop the brackets to
// match the spec; the spec is wrong here.
func (s EventSearch) query() string {
	v := url.Values{}

	for _, f := range []struct {
		name string
		ids  []int
	}{
		{"attendance_grouping_ids[]", s.AttendanceGroupingIDs},
		{"campus_ids[]", s.CampusIDs},
		{"group_ids[]", s.GroupIDs},
		{"group_type_ids[]", s.GroupTypeIDs},
		{"department_ids[]", s.DepartmentIDs},
		{"event_ids[]", s.EventIDs},
	} {
		for _, id := range f.ids {
			v.Add(f.name, strconv.Itoa(id))
		}
	}

	if s.Name != "" {
		v.Set("name", s.Name)
	}
	if s.RangeType != "" {
		v.Set("range_type", string(s.RangeType))
	}
	if s.Page > 0 {
		v.Set("page", strconv.Itoa(s.Page))
	}
	if s.PerPage > 0 {
		v.Set("per_page", strconv.Itoa(s.PerPage))
	}

	if len(v) == 0 {
		return "events/search"
	}
	return "events/search?" + v.Encode()
}

// AttendanceGroupings returns every attendance grouping defined for the
// church, which is how attendance grouping IDs are discovered for use with
// SearchEvents.
func AttendanceGroupings(t *ccbapi.Token, c *ccbapi.Credentials) ([]AttendanceGrouping, error) {
	return attendanceGroupings(ccbapi.Call, t, c)
}

func attendanceGroupings(call caller, t *ccbapi.Token, c *ccbapi.Credentials) ([]AttendanceGrouping, error) {
	body, err := call("GET", "church/attendance_groupings", t, c)
	if err != nil {
		return nil, fmt.Errorf("fetching attendance groupings: %w", err)
	}

	var groupings []AttendanceGrouping
	if err := json.Unmarshal(body, &groupings); err != nil {
		return nil, fmt.Errorf("decoding attendance groupings: %w", err)
	}

	return groupings, nil
}

// AttendanceGroupingByName looks up a single grouping by name, matched
// case-insensitively, so callers can filter by the name staff use rather
// than an opaque ID.
func AttendanceGroupingByName(t *ccbapi.Token, c *ccbapi.Credentials, name string) (AttendanceGrouping, error) {
	return attendanceGroupingByName(ccbapi.Call, t, c, name)
}

func attendanceGroupingByName(call caller, t *ccbapi.Token, c *ccbapi.Credentials, name string) (AttendanceGrouping, error) {
	groupings, err := attendanceGroupings(call, t, c)
	if err != nil {
		return AttendanceGrouping{}, err
	}

	for _, g := range groupings {
		if strings.EqualFold(g.Name, name) {
			return g, nil
		}
	}

	return AttendanceGrouping{}, fmt.Errorf("no attendance grouping named %q", name)
}

// SearchEvents returns one page of events matching the search.
func SearchEvents(t *ccbapi.Token, c *ccbapi.Credentials, s EventSearch) ([]Event, error) {
	return searchEvents(ccbapi.Call, t, c, s)
}

func searchEvents(call caller, t *ccbapi.Token, c *ccbapi.Credentials, s EventSearch) ([]Event, error) {
	body, err := call("GET", s.query(), t, c)
	if err != nil {
		return nil, err
	}

	var events []Event
	if err := json.Unmarshal(body, &events); err != nil {
		return nil, fmt.Errorf("decoding event search results: %w", err)
	}

	return events, nil
}

// SearchAllEvents pages through the search and returns every match. The
// search's own Page and PerPage are ignored, since paging is handled here.
func SearchAllEvents(t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch) ([]Event, error) {
	return searchAllEvents(ccbapi.Call, t, c, log, s)
}

func searchAllEvents(call caller, t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch) ([]Event, error) {
	s.PerPage = eventSearchPageSize

	var all []Event
	for page := 1; ; page++ {
		s.Page = page

		events, err := searchEvents(call, t, c, s)
		if err != nil {
			return nil, fmt.Errorf("searching events page %d: %w", page, err)
		}
		log.Debug("fetched event search page", "page", page, "count", len(events))

		all = append(all, events...)
		if len(events) < eventSearchPageSize {
			return all, nil
		}
	}
}

// EventsByAttendanceGrouping fetches every event for each of the church's
// attendance groupings, keyed by grouping. Groupings with no events are
// present with an empty slice, so the result doubles as the full list of
// groupings.
//
// Note that CCB filters by grouping server-side, so this costs at least one
// request per grouping.
func EventsByAttendanceGrouping(t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch) (map[AttendanceGrouping][]Event, error) {
	return eventsByAttendanceGrouping(ccbapi.Call, t, c, log, s)
}

func eventsByAttendanceGrouping(call caller, t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch) (map[AttendanceGrouping][]Event, error) {
	groupings, err := attendanceGroupings(call, t, c)
	if err != nil {
		return nil, err
	}

	byGrouping := make(map[AttendanceGrouping][]Event, len(groupings))
	for _, g := range groupings {
		s.AttendanceGroupingIDs = []int{g.ID}

		events, err := searchAllEvents(call, t, c, log, s)
		if err != nil {
			return nil, fmt.Errorf("searching events for grouping %q: %w", g.Name, err)
		}
		log.Debug("fetched events for attendance grouping", "grouping", g.Name, "id", g.ID, "count", len(events))

		byGrouping[g] = events
	}

	return byGrouping, nil
}

// AttendanceGroupingReportCSV writes a CSV of each attendance grouping and
// the events tallied under it, one row per event, grouping name repeated
// down the rows so the file sorts and filters as a spreadsheet.
//
// Groupings with no matching events still get a row, with the event columns
// left empty, so an empty grouping is visible rather than silently absent.
func AttendanceGroupingReportCSV(t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch, outputPath string) error {
	return attendanceGroupingReportCSV(ccbapi.Call, t, c, log, s, outputPath)
}

func attendanceGroupingReportCSV(call caller, t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, s EventSearch, outputPath string) error {
	byGrouping, err := eventsByAttendanceGrouping(call, t, c, log, s)
	if err != nil {
		return err
	}

	f, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("creating csv: %w", err)
	}
	defer f.Close()

	w := csv.NewWriter(f)
	defer w.Flush()

	if err := w.Write([]string{"grouping_id", "grouping", "event_id", "event", "start"}); err != nil {
		return fmt.Errorf("writing csv header: %w", err)
	}

	total := 0
	for _, g := range sortedGroupings(byGrouping) {
		events := byGrouping[g]
		id := strconv.Itoa(g.ID)

		if len(events) == 0 {
			if err := w.Write([]string{id, g.Name, "", "", ""}); err != nil {
				return fmt.Errorf("writing csv row: %w", err)
			}
			continue
		}

		for _, e := range sortedEvents(events) {
			if err := w.Write([]string{id, g.Name, strconv.Itoa(e.ID), e.Name, e.Start}); err != nil {
				return fmt.Errorf("writing csv row: %w", err)
			}
			total++
		}
	}

	log.Info("attendance grouping report written",
		"path", outputPath, "groupings", len(byGrouping), "events", total)
	return nil
}

// sortedGroupings orders groupings by name so report output is stable, since
// eventsByAttendanceGrouping returns a map.
func sortedGroupings(byGrouping map[AttendanceGrouping][]Event) []AttendanceGrouping {
	groupings := make([]AttendanceGrouping, 0, len(byGrouping))
	for g := range byGrouping {
		groupings = append(groupings, g)
	}

	sort.Slice(groupings, func(i, j int) bool {
		if groupings[i].Name != groupings[j].Name {
			return groupings[i].Name < groupings[j].Name
		}
		return groupings[i].ID < groupings[j].ID
	})

	return groupings
}

// sortedEvents orders a grouping's events by start date, falling back to
// name for events sharing a start or missing one.
func sortedEvents(events []Event) []Event {
	sorted := make([]Event, len(events))
	copy(sorted, events)

	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].Name < sorted[j].Name
	})

	return sorted
}
