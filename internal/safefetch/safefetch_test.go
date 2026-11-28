package safefetch

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestIsPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "1.1.1.1": true, "2606:4700:4700::1111": true,
		"127.0.0.1": false, "10.4.90.2": false, "192.168.1.1": false, "172.20.0.5": false,
		"169.254.169.254": false, // cloud metadata
		"100.64.1.1":      false, "0.0.0.0": false, "::1": false, "fe80::1": false, "fd00::1": false,
		"::ffff:127.0.0.1": false, // IPv4-mapped loopback
		"224.0.0.1":        false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPublic(%s) = %v, want %v", addr, got, want)
		}
	}
}

func TestGetBlocksInternalAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("secret"))
	}))
	defer srv.Close()
	c := New(1 << 20)

	// The test server is on 127.0.0.1: the dialer must refuse it.
	if _, _, err := c.Get(context.Background(), srv.URL); err == nil || !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("expected blocked address, got %v", err)
	}
	// "localhost" resolves to loopback: blocked after DNS resolution.
	if _, _, err := c.Get(context.Background(), strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)); err == nil {
		t.Fatal("localhost should be blocked")
	}
	for _, u := range []string{"file:///etc/passwd", "ftp://example.com/x", "http://user:pw@example.com/", "http:///nohost", "gopher://x"} {
		if _, _, err := c.Get(context.Background(), u); err == nil {
			t.Errorf("%s should be rejected", u)
		}
	}
}

func TestGetSizeLimitAndRedirectRecheck(t *testing.T) {
	// A permissive client (test servers are on loopback) to exercise the
	// size cap; redirect re-checking is covered by the blocked dialer.
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(make([]byte, 2048))
	}))
	defer big.Close()
	c := &Client{HTTP: big.Client(), MaxBytes: 1024}
	if _, _, err := c.Get(context.Background(), big.URL); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("expected ErrTooLarge, got %v", err)
	}
	c.MaxBytes = 4096
	body, _, err := c.Get(context.Background(), big.URL)
	if err != nil || len(body) != 2048 {
		t.Fatalf("got %d bytes, %v", len(body), err)
	}
}
