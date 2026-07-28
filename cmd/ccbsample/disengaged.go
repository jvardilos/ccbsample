package main

import (
	"encoding/csv"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jvardilos/ccbapi"
)

const (
	inactivityThreshold = 6 * 7 * 24 * time.Hour // 6 weeks
	lookbackWindow      = 365 * 24 * time.Hour   // 12 months
	searchPageSize      = 100
)

// DisengagedMembersCSV writes a CSV of individuals whose most recent
// attendance or giving activity is more than 6 weeks old but occurred
// within the past 12 months.
//
// Note: CCB's bulk individual search returns last-attended and last-giving
// dates directly, but has no equivalent for serving activity, so serving
// history isn't part of this signal (unlike the original per-individual
// metrics version, which checked all three).
func DisengagedMembersCSV(t *ccbapi.Token, c *ccbapi.Credentials, log *slog.Logger, outputPath string) error {
	now := time.Now()
	cutoff := now.Add(-inactivityThreshold)
	lookback := now.Add(-lookbackWindow)

	f, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("creating csv: %w", err)
	}
	defer f.Close()

	w := csv.NewWriter(f)
	defer w.Flush()

	if err := w.Write([]string{"id", "name", "email", "last_interaction"}); err != nil {
		return fmt.Errorf("writing csv header: %w", err)
	}

	seen, matched := 0, 0
	for page := 1; ; page++ {
		results, err := ccbapi.SearchIndividuals(t, c, page, searchPageSize)
		if err != nil {
			return fmt.Errorf("searching individuals page %d: %w", page, err)
		}
		log.Debug("fetched individuals search page", "page", page, "count", len(results))

		if len(results) == 0 {
			break
		}
		seen += len(results)

		for _, ind := range results {
			lastInteraction, everActive := lastInteractionDate(ind, log)
			if !everActive {
				continue
			}

			if lastInteraction.After(cutoff) || lastInteraction.Before(lookback) {
				continue
			}

			if err := w.Write([]string{
				fmt.Sprintf("%d", ind.ID),
				ind.Name,
				ind.Email,
				lastInteraction.Format("2006-01-02"),
			}); err != nil {
				return fmt.Errorf("writing csv row: %w", err)
			}
			matched++
		}

		if len(results) < searchPageSize {
			break
		}
	}

	log.Info("disengaged members csv written", "path", outputPath, "seen", seen, "matched", matched)
	return nil
}

// lastInteractionDate returns the most recent of an individual's attendance
// and giving activity. everActive is false if neither has any recorded
// history.
func lastInteractionDate(ind ccbapi.IndividualActivity, log *slog.Logger) (time.Time, bool) {
	var latest time.Time
	everActive := false

	for _, raw := range []string{ind.LastAttendedDate, ind.LastGivingDate} {
		d, err := parseMetricDate(raw)
		if err != nil {
			continue
		}
		everActive = true
		if d.After(latest) {
			latest = d
		}
	}

	if !everActive {
		log.Debug("no recorded activity", "id", ind.ID)
	}

	return latest, everActive
}

func parseMetricDate(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, fmt.Errorf("empty date")
	}
	if d, err := time.Parse("2006-01-02", value); err == nil {
		return d, nil
	}
	return time.Parse(time.RFC3339, value)
}
