package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// ---------------------------------------------------------------------------
// extractZip tests
// ---------------------------------------------------------------------------

// makeTestZip writes an in-memory zip to a temp file and returns the path.
// entries is a map of name→content.
func makeTestZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	w := zip.NewWriter(f)
	for name, content := range entries {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

func TestExtractZip_safe(t *testing.T) {
	zipPath := makeTestZip(t, map[string]string{
		"terraform":                            "fake-binary",
		"plugins/registry.terraform.io/a/b/c": "fake-plugin",
	})
	destDir := t.TempDir()

	if err := extractZip(zipPath, destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	for _, rel := range []string{"terraform", "plugins/registry.terraform.io/a/b/c"} {
		if _, err := os.Stat(filepath.Join(destDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("expected file %q to exist: %v", rel, err)
		}
	}
}

func TestExtractZip_pathTraversal_dotdot(t *testing.T) {
	// Craft a zip with an entry whose name walks outside the destination.
	f, err := os.CreateTemp(t.TempDir(), "evil-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	// Use a path that starts clean but collapses to traverse upward.
	fw, err := w.Create("../evil.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("evil")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}

	destDir := t.TempDir()
	err = extractZip(f.Name(), destDir)
	if err == nil {
		t.Fatal("expected an error for path-traversal zip entry, got nil")
	}
	if !strings.Contains(err.Error(), "unsafe zip entry") {
		t.Fatalf("unexpected error message: %s", err)
	}
}

func TestExtractZip_pathTraversal_absolute(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "abs-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	fw, err := w.Create("/etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}

	destDir := t.TempDir()
	if err := extractZip(f.Name(), destDir); err == nil {
		t.Fatal("expected error for absolute zip entry path, got nil")
	}
}

// ---------------------------------------------------------------------------
// findLocalProviderBinary tests
// ---------------------------------------------------------------------------

// buildLocalPluginDir creates the canonical directory layout:
//
//	<root>/<host>/<namespace>/<type>/<version>/<os>_<arch>/terraform-provider-<type>
func buildLocalPluginDir(t *testing.T, host, ns, typ, ver, osName, archName string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, host, ns, typ, ver, fmt.Sprintf("%s_%s", osName, archName))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, fmt.Sprintf("terraform-provider-%s", typ))
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestFindLocalProviderBinary_found(t *testing.T) {
	root := buildLocalPluginDir(t, "example.com", "myorg", "myprovider", "1.2.3", "linux", "amd64")

	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	bin, found := findLocalProviderBinary(root, src, "1.2.3", "linux", "amd64")
	if !found {
		t.Fatal("expected provider binary to be found")
	}
	if !strings.HasSuffix(bin, "terraform-provider-myprovider") {
		t.Fatalf("unexpected binary path: %s", bin)
	}
}

func TestFindLocalProviderBinary_constraintMismatch(t *testing.T) {
	root := buildLocalPluginDir(t, "example.com", "myorg", "myprovider", "1.2.3", "linux", "amd64")

	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	_, found := findLocalProviderBinary(root, src, ">= 2.0.0", "linux", "amd64")
	if found {
		t.Fatal("expected no match for non-satisfying constraint")
	}
}

func TestFindLocalProviderBinary_wrongPlatform(t *testing.T) {
	root := buildLocalPluginDir(t, "example.com", "myorg", "myprovider", "1.2.3", "linux", "amd64")

	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	_, found := findLocalProviderBinary(root, src, "1.2.3", "darwin", "amd64")
	if found {
		t.Fatal("expected no match for wrong platform")
	}
}

func TestFindLocalProviderBinary_prefersNewest(t *testing.T) {
	root := t.TempDir()
	for _, ver := range []string{"1.0.0", "1.2.3", "1.1.0"} {
		dir := filepath.Join(root, "example.com", "myorg", "myprovider", ver, "linux_amd64")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "terraform-provider-myprovider")
		if err := os.WriteFile(bin, []byte("fake"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	bin, found := findLocalProviderBinary(root, src, ">= 1.0.0", "linux", "amd64")
	if !found {
		t.Fatal("expected a binary to be found")
	}
	// The newest satisfying version (1.2.3) should be preferred.
	if !strings.Contains(bin, "1.2.3") {
		t.Fatalf("expected newest version (1.2.3) to be selected, got path: %s", bin)
	}
}
