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

func CCB() error {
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

	body, err := ccbapi.Call("GET", "individuals", t, &c)
	if err != nil {
		return err
	}

	fmt.Println(string(body)) // or json.Unmarshal if you'd like
	return nil
}

func main() {
	CCB()
}
