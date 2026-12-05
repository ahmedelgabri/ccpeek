package cmd

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"testing"
)

// TestMain keeps every command test off the network. The daily price
// check is switched off, and any other request to a host that is not
// this machine fails instead of reaching the internet.
func TestMain(m *testing.M) {
	os.Setenv("CCPEEK_NO_PRICING_REFRESH", "1")
	http.DefaultTransport = loopbackOnly{next: http.DefaultTransport}
	os.Exit(m.Run())
}

type loopbackOnly struct{ next http.RoundTripper }

func (l loopbackOnly) RoundTrip(r *http.Request) (*http.Response, error) {
	if ip := net.ParseIP(r.URL.Hostname()); r.URL.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return nil, fmt.Errorf("tests must not reach the network: %s", r.URL)
	}
	return l.next.RoundTrip(r)
}
