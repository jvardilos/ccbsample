package main

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/joho/godotenv"
	"github.com/jvardilos/ccbapi"
)

func newLogger() *slog.Logger {
	level := slog.LevelInfo
	if err := level.UnmarshalText([]byte(os.Getenv("LOG_LEVEL"))); err != nil {
		level = slog.LevelInfo
	}

	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

func run() error {
	if err := godotenv.Load(); err != nil {
		return fmt.Errorf("loading .env: %w", err)
	}

	log := newLogger()
	ccbapi.SetLogger(log)

	c := ccbapi.Credentials{
		Subdomain: os.Getenv("SUBDOMAIN"),
		Client:    os.Getenv("CLIENT_ID"),
		Secret:    os.Getenv("CLIENT_SECRET"),
	}

	t, err := ccbapi.Authorize(&c)
	if err != nil {
		return err
	}

	log.Debug("granted oauth scope", "scope", t.Scope)

	return AttendanceGroupingReportCSV(t, &c, log, EventSearch{RangeType: RangeAll}, "attendance_groupings.csv")
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
