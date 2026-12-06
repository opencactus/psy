package api

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

// NewLogger gives every service the same JSON log format. Never log event bodies,
// credentials, or customer details; use transaction_id to correlate work instead.
func NewLogger(service string, output io.Writer, level string) *slog.Logger {
	var minimum slog.Level
	if err := minimum.UnmarshalText([]byte(strings.ToUpper(level))); err != nil {
		minimum = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(output, &slog.HandlerOptions{Level: minimum})).With("service", service)
}

func SetupLogger(service string) {
	slog.SetDefault(NewLogger(service, os.Stdout, os.Getenv("LOG_LEVEL")))
}
