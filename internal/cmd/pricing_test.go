package cmd

import (
	"errors"
	"strings"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/ingest"
)

// TestPricingLoggerReportsAFailureStreakOnce: an offline machine logs the
// first failed check, not one per hour.
func TestPricingLoggerReportsAFailureStreakOnce(t *testing.T) {
	var lines []string
	report := pricingLogger(func(f string, a ...any) { lines = append(lines, f) })
	offline := errors.New("offline")
	report(ingest.PricingUpdate{}, offline)
	report(ingest.PricingUpdate{}, offline)
	report(ingest.PricingUpdate{Stored: true}, nil)
	report(ingest.PricingUpdate{}, offline)
	if len(lines) != 3 || !strings.Contains(lines[0], "failed") || !strings.Contains(lines[1], "updated") || !strings.Contains(lines[2], "failed") {
		t.Fatalf("log lines = %q, want failed, updated, failed", lines)
	}
}
