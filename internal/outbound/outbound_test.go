package outbound

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"testing"
	"time"
)

func TestBlocked(t *testing.T) {
	for ip, want := range map[string]bool{
		"169.254.169.254":      true,
		"::ffff:169.254.1.1":   true,
		"fe80::1":              true,
		"fd00:ec2::254":        true,
		"100.100.100.200":      true,
		"0.0.0.0":              true,
		"::":                   true,
		"224.0.0.1":            true,
		"127.0.0.1":            false,
		"10.1.2.3":             false,
		"93.184.216.34":        false,
		"2606:2800:220:1::248": false,
	} {
		if got := Blocked(netip.MustParseAddr(ip)); got != want {
			t.Errorf("Blocked(%s) = %v, want %v", ip, got, want)
		}
	}
}

func TestClientsRefuseBlockedAddresses(t *testing.T) {
	for name, c := range map[string]*http.Client{"client": Client(time.Second), "no redirect": NoRedirectClient(time.Second)} {
		for _, target := range []string{"http://169.254.169.254/", "http://0.0.0.0:1/"} {
			res, err := c.Get(target)
			if err == nil {
				res.Body.Close()
			}
			if !errors.Is(err, ErrNotAllowed) {
				t.Errorf("%s %s: %v", name, target, err)
			}
		}
	}
}

func TestNoRedirectClientDoesNotFollow(t *testing.T) {
	followed := false
	target := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed = true }))
	defer target.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer first.Close()
	res, err := NoRedirectClient(time.Second).Post(first.URL, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusTemporaryRedirect || followed {
		t.Fatalf("status %d followed %v", res.StatusCode, followed)
	}
}

func TestProxyGuardChecksTheTarget(t *testing.T) {
	proxy := &url.URL{Scheme: "http", Host: "proxy.internal:3128"}
	guard := guardProxy(func(*http.Request) (*url.URL, error) { return proxy, nil },
		func(_ context.Context, _, host string) ([]netip.Addr, error) {
			if host == "metadata.internal" {
				return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
			}
			return nil, errors.New("no such host")
		})
	for target, blocked := range map[string]bool{
		"http://169.254.169.254/":              true,
		"http://metadata.internal/":            true,
		"http://only-the-proxy-knows.example/": false,
	} {
		r, err := http.NewRequest("POST", target, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := guard(r)
		if blocked != errors.Is(err, ErrNotAllowed) || (!blocked && got != proxy) {
			t.Errorf("%s: proxy %v err %v", target, got, err)
		}
	}
}
