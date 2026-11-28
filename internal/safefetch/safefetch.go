// Package safefetch downloads user-supplied URLs without letting them
// reach internal services (SSRF). Every connection - including ones made
// while following redirects, and after DNS resolution, so DNS rebinding
// can't sneak through - is checked against loopback, private, link-local
// (cloud metadata), CGNAT, multicast and other non-public ranges.
package safefetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

var ErrBlockedAddress = errors.New("address is not a public internet address")

// blockedPrefixes are destinations a user-supplied URL may never reach.
var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "64:ff9b::/96", "100::/64", "2001:db8::/32", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// IsPublic reports whether ip is a routable public address.
func IsPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// StatusError is returned when the server answers with a non-200 status.
type StatusError struct{ Code int }

func (e *StatusError) Error() string { return fmt.Sprintf("server returned %d", e.Code) }

// ErrTooLarge is returned when the body exceeds MaxBytes.
var ErrTooLarge = errors.New("file is too large")

// Client fetches URLs with SSRF protection, a timeout and a size cap.
type Client struct {
	HTTP     *http.Client
	MaxBytes int64
}

// New returns a Client that only connects to public addresses.
func New(maxBytes int64) *Client {
	dialer := &net.Dialer{
		Timeout: 10 * time.Second,
		// Control runs after DNS resolution, on the exact IP being dialed.
		Control: func(network, address string, _ syscall.RawConn) error {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return err
			}
			ip, err := netip.ParseAddr(host)
			if err != nil || !IsPublic(ip) {
				return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
			}
			return nil
		},
	}
	transport := &http.Transport{
		Proxy:                 nil, // never route through an (internal) proxy
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return &Client{
		HTTP: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return errors.New("too many redirects")
				}
				return checkURL(req.URL)
			},
		},
		MaxBytes: maxBytes,
	}
}

func checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q (use http or https)", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URLs with credentials aren't allowed")
	}
	if u.Host == "" {
		return errors.New("URL has no host")
	}
	return nil
}

// Get downloads rawURL, returning the body (at most MaxBytes) and the
// final URL after redirects.
func (c *Client) Get(ctx context.Context, rawURL string) ([]byte, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", fmt.Errorf("invalid URL: %w", err)
	}
	if err := checkURL(u); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "local-recipes/1.0 (image import)")
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,image/gif,image/*;q=0.8")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", &StatusError{Code: resp.StatusCode}
	}
	if resp.ContentLength > c.MaxBytes {
		return nil, "", ErrTooLarge
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.MaxBytes+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > c.MaxBytes {
		return nil, "", ErrTooLarge
	}
	return body, resp.Request.URL.String(), nil
}
