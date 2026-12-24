// Package outbound builds HTTP clients for addresses that a user chose.
package outbound

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

var ErrNotAllowed = errors.New("address is not allowed")

// Cloud instance-metadata endpoints that are not covered by the link-local range.
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("100.100.100.200"),
}

// Blocked reports addresses that an outbound request must never reach: link-local
// (which holds the 169.254.169.254 metadata service), unspecified (0.0.0.0
// connects to the local host), multicast, and the other known metadata IPs.
// Loopback and private ranges stay open: Prometheus and webhooks live there.
func Blocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	for _, m := range metadataAddrs {
		if ip == m {
			return true
		}
	}
	return false
}

// guardDial runs on the resolved address of every connection, so redirects
// and DNS rebinding cannot reach a blocked address either.
func guardDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("refusing to connect to %q", host)
	}
	if Blocked(ip) {
		return fmt.Errorf("refusing to connect to %s: %w", ip, ErrNotAllowed)
	}
	return nil
}

// Client is an HTTP client that refuses blocked addresses.
func Client(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: guardDial}).DialContext
	return &http.Client{Timeout: timeout, Transport: tr}
}

// NoRedirectClient is a Client that answers with the redirect instead of
// following it. Behind a proxy the dial guard sees only the proxy, so the
// target is also resolved and checked here.
func NoRedirectClient(timeout time.Duration) *http.Client {
	c := Client(timeout)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	tr := c.Transport.(*http.Transport)
	tr.Proxy = guardProxy(tr.Proxy, net.DefaultResolver.LookupNetIP)
	return c
}

type lookup func(ctx context.Context, network, host string) ([]netip.Addr, error)

func guardProxy(next func(*http.Request) (*url.URL, error), resolve lookup) func(*http.Request) (*url.URL, error) {
	return func(r *http.Request) (*url.URL, error) {
		proxy, err := next(r)
		if proxy == nil || err != nil {
			return proxy, err
		}
		host := r.URL.Hostname()
		ips := []netip.Addr{}
		if ip, err := netip.ParseAddr(host); err == nil {
			ips = append(ips, ip)
		} else if found, err := resolve(r.Context(), "ip", host); err == nil {
			ips = found
		}
		for _, ip := range ips {
			if Blocked(ip) {
				return nil, fmt.Errorf("refusing to connect to %s: %w", ip, ErrNotAllowed)
			}
		}
		return proxy, nil
	}
}
