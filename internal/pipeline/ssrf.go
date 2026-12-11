package pipeline

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

const outboundTimeout = 30 * time.Second

// Cloud instance-metadata endpoints that are not covered by the link-local range.
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("fd00:ec2::254"),
	netip.MustParseAddr("100.100.100.200"),
}

// blockedAddr reports addresses a pipeline step must never reach: link-local
// (which holds the 169.254.169.254 metadata service), unspecified (0.0.0.0
// connects to the local host), multicast, and the other known metadata IPs.
// Loopback and private ranges stay open: Prometheus and webhooks live there.
func blockedAddr(ip netip.Addr) bool {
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
	if blockedAddr(ip) {
		return fmt.Errorf("refusing to connect to %s: address is not allowed", ip)
	}
	return nil
}

// newOutboundClient is the client for the http and metric_gate blocks.
func newOutboundClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: outboundTimeout, KeepAlive: 30 * time.Second, Control: guardDial}).DialContext
	return &http.Client{Timeout: outboundTimeout, Transport: tr}
}
