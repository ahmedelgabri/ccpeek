package pricing

import (
	"testing"
	"time"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

func BenchmarkResolveAtAndPrice(b *testing.B) {
	table, err := Embedded()
	if err != nil {
		b.Fatal(err)
	}
	models := []string{
		"claude-sonnet-4-5-20250929",
		"anthropic/claude-opus-4-5-20251101",
		"claude-haiku-4-5-20251001",
		"openai/gpt-5",
		"gemini-2.5-pro",
	}
	at := time.Date(2026, 2, 15, 12, 0, 0, 0, time.UTC)
	u := canon.Usage{
		InputTokens:        1500,
		OutputTokens:       450,
		CacheReadTokens:    12000,
		CacheWriteTokens:   2000,
		CacheWrite1hTokens: 500,
	}
	input := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens

	b.ReportAllocs()
	b.ResetTimer()
	var sink Amount
	for i := 0; i < b.N; i++ {
		rate, _, ok := table.ResolveAt(models[i%len(models)], at, input)
		if !ok {
			b.Fatalf("unpriced model %s", models[i%len(models)])
		}
		amt, _, err := rate.PriceAmount(u)
		if err != nil {
			b.Fatal(err)
		}
		sink += amt
	}
	if sink == 0 {
		b.Fatal("unexpected zero sink")
	}
}
