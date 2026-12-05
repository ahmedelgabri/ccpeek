package cmd

import (
	"os"
	"testing"
)

// TestMain keeps every command test off the network: serve, mcp and tui
// would otherwise download LiteLLM's prices once they hold the watch lease.
func TestMain(m *testing.M) {
	os.Setenv("CCPEEK_NO_PRICING_REFRESH", "1")
	os.Exit(m.Run())
}
