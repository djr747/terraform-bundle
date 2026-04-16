package main

import (
	"testing"
	"time"
)

func TestBundleFilename(t *testing.T) {
	cmd := &PackageCommand{}
	got := cmd.bundleFilename("1.2.3", time.Date(2026, 4, 16, 22, 47, 0, 0, time.FixedZone("x", -7*60*60)), "linux", "amd64")
	want := "terraform_1.2.3-bundle2026041705_linux_amd64.zip"
	if got != want {
		t.Fatalf("unexpected filename\nwant: %s\ngot:  %s", want, got)
	}
}

func TestCoreURL(t *testing.T) {
	cmd := &PackageCommand{}
	got := cmd.coreURL("1.2.3", "linux", "amd64")
	want := "https://releases.hashicorp.com/terraform/1.2.3/terraform_1.2.3_linux_amd64.zip"
	if got != want {
		t.Fatalf("unexpected URL\nwant: %s\ngot:  %s", want, got)
	}
}
