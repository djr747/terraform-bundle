package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestDistributionDialAddressPolicy(t *testing.T) {
	for _, ip := range []string{
		"127.0.0.1", "::1", "::ffff:127.0.0.1", "10.0.0.1", "172.16.0.1",
		"192.168.0.1", "169.254.169.254", "100.64.0.1", "168.63.129.16",
		"fc00::1", "fe80::1", "64:ff9b::7f00:1", "2002::1",
	} {
		if err := checkDialAddress("tcp", net.JoinHostPort(ip, "443"), nil); err == nil {
			t.Errorf("accepted restricted distribution address %s", ip)
		}
	}
	for _, ip := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if err := checkDialAddress("tcp", net.JoinHostPort(ip, "443"), nil); err != nil {
			t.Errorf("rejected public distribution address %s: %v", ip, err)
		}
	}
}

func TestDistributionClientsRejectLoopback(t *testing.T) {
	var metadata providerDownloadResponse
	if err := getJSON(context.Background(), "https://localhost:1", &metadata); err == nil || !strings.Contains(err.Error(), "require a public IP address") {
		t.Errorf("registry request returned %v", err)
	}
	if err := downloadAndExtractZip("https://127.0.0.1:1", t.TempDir()); err == nil || !strings.Contains(err.Error(), "require a public IP address") {
		t.Errorf("archive request returned %v", err)
	}
}

func TestDistributionRedirectRejectsUnsafeDestinations(t *testing.T) {
	for _, target := range []string{"http://example.com/file.zip", "https://user@example.com/file.zip", "https://127.0.0.1/file.zip"} {
		u, err := url.Parse(target)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkRedirect(&http.Request{URL: u}, nil); err == nil {
			t.Errorf("accepted redirect to %s", target)
		}
	}
}
