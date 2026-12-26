package bootretry

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// redactPGError is a driver error whose text quotes a row value.
type redactPGError struct{}

func (redactPGError) Error() string {
	return `ERROR: invalid input syntax for type uuid: "SECRET-4711" (SQLSTATE 22P02)`
}

func (redactPGError) SQLState() string { return "22P02" }

// captureRedactLog makes the default logger write to the returned buffer.
func captureRedactLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func assertRedacted(t *testing.T, got string) {
	t.Helper()
	if strings.Contains(got, "SECRET-4711") || !strings.Contains(got, "22P02") {
		t.Errorf("want the SQLSTATE and no row value, got %q", got)
	}
}

var errRedactPG = errors.Join(redactPGError{})

func TestRetryLogIsRedacted(t *testing.T) {
	logs := captureRedactLog(t)
	calls := 0
	err := RetryWithDelay(context.Background(), slog.Default(), "connect", time.Millisecond, func() error {
		if calls++; calls == 1 {
			return errRedactPG
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertRedacted(t, logs.String())
}
