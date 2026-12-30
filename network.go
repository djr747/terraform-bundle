package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

var distributionTransport http.RoundTripper = newDistributionTransport()

// Check addresses at dial time, after DNS resolution. The dialer connects to
// the checked address without resolving the hostname a second time.
func newDistributionTransport() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// A proxy would choose the destination address outside this transport.
	transport.Proxy = nil
	transport.DialContext = (&net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
		Control:   checkDialAddress,
	}).DialContext
	return transport
}

//go:embed restricted-networks.txt
var restrictedNetworksFile string

var globalIPv6, restrictedNetworks = loadNetworkPrefixes()

func loadNetworkPrefixes() (netip.Prefix, []netip.Prefix) {
	var prefixes []netip.Prefix
	for _, line := range strings.Split(restrictedNetworksFile, "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			prefixes = append(prefixes, netip.MustParsePrefix(line))
		}
	}
	// The first entry is the IPv6 global unicast range; the rest are exclusions.
	return prefixes[0], prefixes[1:]
}

func distributionGET(ctx context.Context, endpoint string, timeout time.Duration) (*http.Response, error) {
	target, err := url.ParseRequestURI(endpoint)
	if err != nil {
		return nil, err
	}
	if err := checkDistributionURL(target); err != nil {
		return nil, err
	}

	req := &http.Request{Method: http.MethodGet, URL: target, Header: make(http.Header)}
	client := &http.Client{Transport: distributionTransport, Timeout: timeout, CheckRedirect: checkRedirect}
	return client.Do(req.WithContext(ctx))
}

func checkDialAddress(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	return checkPublicDistributionIP(ip)
}

func checkPublicDistributionIP(ip netip.Addr) error {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return fmt.Errorf("distribution requests require a public IP address: %s", ip)
	}
	for _, prefix := range restrictedNetworks {
		if prefix.Contains(ip) {
			return fmt.Errorf("distribution requests require a public IP address: %s", ip)
		}
	}
	return nil
}

func checkDistributionURL(u *url.URL) error {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("distribution requests require an HTTPS URL without credentials")
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil {
		return checkPublicDistributionIP(ip)
	}
	return nil
}

func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	return checkDistributionURL(req.URL)
}
