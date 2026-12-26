package scheduler

import (
	"errors"
	"strings"
	"testing"
)

// redactPGError is a driver error whose text quotes a row value.
type redactPGError struct{}

func (redactPGError) Error() string {
	return `ERROR: invalid input syntax for type uuid: "SECRET-4711" (SQLSTATE 22P02)`
}

func (redactPGError) SQLState() string { return "22P02" }

func assertRedacted(t *testing.T, got string) {
	t.Helper()
	if strings.Contains(got, "SECRET-4711") || !strings.Contains(got, "22P02") {
		t.Errorf("want the SQLSTATE and no row value, got %q", got)
	}
}

var errRedactPG = errors.Join(redactPGError{})

func TestRedacting_sanitizeErr(t *testing.T) {
	assertRedacted(t, sanitizeErr(errRedactPG))
}
