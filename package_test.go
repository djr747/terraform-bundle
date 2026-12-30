package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/go-version"
)

func useTestDistributionTransport(t *testing.T, transport http.RoundTripper) {
	t.Helper()
	original := distributionTransport
	distributionTransport = transport
	t.Cleanup(func() { distributionTransport = original })
}

func TestPackageCommandRejectsUnsafeOSArch(t *testing.T) {
	cases := []struct {
		flag    string
		value   string
		wantFrg string
	}{
		{"-os", "../evil", "invalid -os"},
		{"-os", "linux/amd64", "invalid -os"},
		{"-os", "LINUX", "invalid -os"},
		{"-arch", "..", "invalid -arch"},
		{"-arch", "amd64/../../x", "invalid -arch"},
	}
	for _, tc := range cases {
		var out, errBuf bytes.Buffer
		cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
		code := cmd.Run([]string{tc.flag, tc.value, "nonexistent-config.hcl"})
		if code != 1 {
			t.Errorf("Run(%s %q): expected rc 1, got %d", tc.flag, tc.value, code)
		}
		if !strings.Contains(errBuf.String(), tc.wantFrg) {
			t.Errorf("Run(%s %q): expected %q in stderr, got %q", tc.flag, tc.value, tc.wantFrg, errBuf.String())
		}
	}
	// valid values pass validation and fail later on the missing config file
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", "nonexistent-config.hcl"}); code != 1 {
		t.Errorf("valid -os/-arch: expected rc 1 from missing config, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "Failed to read config") {
		t.Errorf("valid -os/-arch: expected config-load failure, got %q", errBuf.String())
	}
}

func TestBundleFilename(t *testing.T) {
	got := bundleFilename("terraform", "1.2.3", time.Date(2026, 4, 16, 22, 47, 0, 0, time.FixedZone("x", -7*60*60)), "linux", "amd64")
	want := "terraform_1.2.3-bundle2026041705_linux_amd64.zip"
	if got != want {
		t.Fatalf("unexpected filename\nwant: %s\ngot:  %s", want, got)
	}
}

func TestCoreURL(t *testing.T) {
	got := coreURL("terraform", "1.2.3", "linux", "amd64")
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
		"terraform":                           "fake-binary",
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
	bin, found := findLocalProviderBinary(os.DirFS(root), src, "1.2.3", "linux", "amd64")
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
	_, found := findLocalProviderBinary(os.DirFS(root), src, ">= 2.0.0", "linux", "amd64")
	if found {
		t.Fatal("expected no match for non-satisfying constraint")
	}
}

func TestFindLocalProviderBinary_wrongPlatform(t *testing.T) {
	root := buildLocalPluginDir(t, "example.com", "myorg", "myprovider", "1.2.3", "linux", "amd64")

	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	_, found := findLocalProviderBinary(os.DirFS(root), src, "1.2.3", "darwin", "amd64")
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
	bin, found := findLocalProviderBinary(os.DirFS(root), src, ">= 1.0.0", "linux", "amd64")
	if !found {
		t.Fatal("expected a binary to be found")
	}
	// The newest satisfying version (1.2.3) should be preferred.
	if !strings.Contains(bin, "1.2.3") {
		t.Fatalf("expected newest version (1.2.3) to be selected, got path: %s", bin)
	}
}

// makeZipBytes builds an in-memory zip archive and returns the raw bytes.
func makeZipBytes(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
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
	return buf.Bytes()
}

// ---------------------------------------------------------------------------
// providerDisplay
// ---------------------------------------------------------------------------

func TestProviderDisplay(t *testing.T) {
	src := providerSource{Host: "registry.terraform.io", Namespace: "hashicorp", Type: "aws"}
	got := providerDisplay(src)
	if got != "hashicorp/aws" {
		t.Fatalf("expected 'hashicorp/aws', got %q", got)
	}
}

// ---------------------------------------------------------------------------
// copyFile
// ---------------------------------------------------------------------------

func TestCopyFile_happyPath(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	dst := filepath.Join(dir, "dst.txt")
	if err := os.WriteFile(src, []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := copyFile(os.DirFS(filepath.Dir(src)), filepath.Base(src), dst); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("failed to read dst: %s", err)
	}
	if string(data) != "hello world" {
		t.Fatalf("unexpected content: %q", string(data))
	}
}

func TestCopyFile_missingSrc(t *testing.T) {
	err := copyFile(os.DirFS(t.TempDir()), "missing.txt", filepath.Join(t.TempDir(), "dst.txt"))
	if err == nil {
		t.Fatal("expected error for missing source file")
	}
}

func TestCopyFile_srcIsDirectory(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(t.TempDir(), "dst.txt")
	err := copyFile(os.DirFS(dir), ".", dst)
	if err == nil {
		t.Fatal("expected error when source is directory")
	}
	if !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// zipDir
// ---------------------------------------------------------------------------

func TestZipDir_happyPath(t *testing.T) {
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "file1.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(srcDir, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "file2.txt"), []byte("world"), 0o644); err != nil {
		t.Fatal(err)
	}

	outZip := filepath.Join(t.TempDir(), "out.zip")
	if err := zipDir(srcDir, outZip); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	r, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatalf("failed to open output zip: %s", err)
	}
	defer r.Close()

	names := make(map[string]bool)
	for _, f := range r.File {
		names[f.Name] = true
	}
	if !names["file1.txt"] {
		t.Error("expected file1.txt in zip")
	}
	if !names["subdir/file2.txt"] {
		t.Error("expected subdir/file2.txt in zip")
	}
}

func TestZipDir_createError(t *testing.T) {
	srcDir := t.TempDir()
	err := zipDir(srcDir, "/nonexistent/dir/output.zip")
	if err == nil {
		t.Fatal("expected error when output path is invalid")
	}
}

func TestZipDir_walkError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	srcDir := t.TempDir()
	subDir := filepath.Join(srcDir, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Remove read permission: Walk can enter the directory (x bit set) but
	// can't list its contents (no r bit), triggering the walkErr != nil path.
	if err := os.Chmod(subDir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(subDir, 0o755) })

	outZip := filepath.Join(t.TempDir(), "out.zip")
	err := zipDir(srcDir, outZip)
	if err == nil {
		t.Fatal("expected error for walk error due to unreadable subdir")
	}
}

// ---------------------------------------------------------------------------
// extractZip additional paths
// ---------------------------------------------------------------------------

func TestExtractZip_nonExistentZip(t *testing.T) {
	err := extractZip("/nonexistent/path.zip", t.TempDir())
	if err == nil {
		t.Fatal("expected error for non-existent zip")
	}
}

func TestExtractZip_directoryEntry(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "subdir/"}
	hdr.SetMode(0o755 | os.ModeDir)
	if _, err := w.CreateHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmpFile.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	destDir := t.TempDir()
	if err := extractZip(tmpFile.Name(), destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "subdir")); err != nil {
		t.Fatalf("expected subdir to exist: %v", err)
	}
}

func TestExtractZip_fileWithZeroMode(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	// Use SetMode(0) so that when the zip is read back f.Mode() returns 0,
	// which triggers the fallback mode = 0o755 branch in extractZip.
	hdr := &zip.FileHeader{Name: "binary"}
	hdr.SetMode(0)
	fw, err := w.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("#!/bin/sh")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmpFile.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	destDir := t.TempDir()
	if err := extractZip(tmpFile.Name(), destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	info, err := os.Stat(filepath.Join(destDir, "binary"))
	if err != nil {
		t.Fatalf("expected file to exist: %v", err)
	}
	// After the mode-0 fallback, the file must be owner-executable (0755 & ~umask).
	if info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("expected executable bit set, got mode %v", info.Mode().Perm())
	}
}

func TestExtractZip_specialModeBitsStripped(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	// A malicious archive can carry setuid/sticky bits in the entry mode;
	// extraction must not propagate them to the filesystem.
	hdr := &zip.FileHeader{Name: "setuid-binary"}
	hdr.SetMode(os.ModeSetuid | os.ModeSticky | 0o755)
	fw, err := w.CreateHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write([]byte("#!/bin/sh")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmpFile.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	// sanity: the probe archive really carries the special bits
	r, err := zip.OpenReader(tmpFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	if m := r.File[0].Mode(); m&os.ModeSetuid == 0 || m&os.ModeSticky == 0 {
		r.Close()
		t.Skipf("zip round-trip dropped special bits (mode %v); cannot exercise the fix", m)
	}
	r.Close()

	destDir := t.TempDir()
	if err := extractZip(tmpFile.Name(), destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	info, err := os.Stat(filepath.Join(destDir, "setuid-binary"))
	if err != nil {
		t.Fatalf("expected file to exist: %v", err)
	}
	if info.Mode()&os.ModeSetuid != 0 {
		t.Errorf("setuid bit propagated from zip entry: %v", info.Mode())
	}
	if info.Mode()&os.ModeSticky != 0 {
		t.Errorf("sticky bit propagated from zip entry: %v", info.Mode())
	}
	if got := info.Mode().Perm(); got != 0o755 {
		t.Errorf("permission bits not preserved: got %o, want 755", got)
	}
}

// ---------------------------------------------------------------------------
// getJSON
// ---------------------------------------------------------------------------

func TestGetJSON_success(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"key": "value"})
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	var result map[string]string
	if err := getJSON(context.Background(), ts.URL, &result); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if result["key"] != "value" {
		t.Fatalf("unexpected result: %v", result)
	}
}

func TestGetJSON_non200(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("not found"))
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	var result map[string]string
	err := getJSON(context.Background(), ts.URL, &result)
	if err == nil {
		t.Fatal("expected error for non-200 response")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestGetJSON_invalidJSON(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("not-json!!!"))
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	var result map[string]string
	if err := getJSON(context.Background(), ts.URL, &result); err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestGetJSON_badURL(t *testing.T) {
	var result map[string]string
	err := getJSON(context.Background(), "://bad-url", &result)
	if err == nil {
		t.Fatal("expected error for bad URL")
	}
}

// ---------------------------------------------------------------------------
// downloadAndExtractZip
// ---------------------------------------------------------------------------

func TestDownloadAndExtractZip_success(t *testing.T) {
	zipBytes := makeZipBytes(t, map[string]string{"file.txt": "hello"})
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	destDir := t.TempDir()
	if err := downloadAndExtractZip(ts.URL+"/test.zip", destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if _, err := os.Stat(filepath.Join(destDir, "file.txt")); err != nil {
		t.Fatalf("expected file.txt to exist: %v", err)
	}
}

func TestDownloadAndExtractZip_non200(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	err := downloadAndExtractZip(ts.URL+"/test.zip", t.TempDir())
	if err == nil {
		t.Fatal("expected error for non-200 response")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestDownloadAndExtractZip_badURL(t *testing.T) {
	err := downloadAndExtractZip("://bad-url", t.TempDir())
	if err == nil {
		t.Fatal("expected error for bad URL")
	}
}

// ---------------------------------------------------------------------------
// resolveProviderVersion
// ---------------------------------------------------------------------------

func TestResolveProviderVersion_success(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"versions":[`+
			`{"version":"2.0.0","platforms":[{"os":"linux","arch":"amd64"}]},`+
			`{"version":"1.5.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	src := providerSource{Host: tsURL.Host, Namespace: "testns", Type: "testtype"}
	constraint, err := version.NewConstraint(">= 1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	v, err := resolveProviderVersion(context.Background(), src, constraint, "linux", "amd64")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if v != "2.0.0" {
		t.Fatalf("expected 2.0.0, got %s", v)
	}
}

func TestResolveProviderVersion_noMatch(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Version exists but only for windows, not linux
		io.WriteString(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":"windows","arch":"amd64"}]}]}`)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	src := providerSource{Host: tsURL.Host, Namespace: "testns", Type: "testtype"}
	constraint, _ := version.NewConstraint(">= 1.0.0")

	_, err := resolveProviderVersion(context.Background(), src, constraint, "linux", "amd64")
	if err == nil {
		t.Fatal("expected error when no versions match")
	}
	if !strings.Contains(err.Error(), "no versions match") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestResolveProviderVersion_httpError(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("not found"))
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	src := providerSource{Host: tsURL.Host, Namespace: "testns", Type: "testtype"}
	constraint, _ := version.NewConstraint(">= 1.0.0")

	_, err := resolveProviderVersion(context.Background(), src, constraint, "linux", "amd64")
	if err == nil {
		t.Fatal("expected error for HTTP error")
	}
}

func TestResolveProviderVersion_skipInvalidVersion(t *testing.T) {
	// Server returns a mix of invalid and valid semver; the invalid one is skipped.
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"versions":[`+
			`{"version":"not-semver","platforms":[{"os":"linux","arch":"amd64"}]},`+
			`{"version":"1.0.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	src := providerSource{Host: tsURL.Host, Namespace: "testns", Type: "testtype"}
	constraint, _ := version.NewConstraint(">= 1.0.0")

	v, err := resolveProviderVersion(context.Background(), src, constraint, "linux", "amd64")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if v != "1.0.0" {
		t.Fatalf("expected 1.0.0, got %s", v)
	}
}

// ---------------------------------------------------------------------------
// downloadAndExtractProviderArchive
// ---------------------------------------------------------------------------

func TestDownloadAndExtractProviderArchive_nonHTTPSDownloadURL(t *testing.T) {
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{
			"download_url": "http://example.com/provider.zip", // non-HTTPS
		})
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	src := providerSource{Host: tsURL.Host, Namespace: "ns", Type: "mytype"}

	err := downloadAndExtractProviderArchive(context.Background(), src, "1.0.0", "linux", "amd64", t.TempDir())
	if err == nil {
		t.Fatal("expected error for non-HTTPS download URL")
	}
	if !strings.Contains(err.Error(), "require an HTTPS URL") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestDownloadAndExtractProviderArchive_success(t *testing.T) {
	zipBytes := makeZipBytes(t, map[string]string{"terraform-provider-mytype_v1.0.0_x5": "fake"})

	// The server handles both the metadata request and the zip download.
	var tsURL *url.URL
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/download/linux/amd64") {
			json.NewEncoder(w).Encode(map[string]string{
				"download_url": "https://" + tsURL.Host + "/provider.zip",
			})
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)
	parsed, _ := url.Parse(ts.URL)
	tsURL = parsed

	src := providerSource{Host: tsURL.Host, Namespace: "ns", Type: "mytype"}
	destDir := t.TempDir()
	if err := downloadAndExtractProviderArchive(context.Background(), src, "1.0.0", "linux", "amd64", destDir); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// PackageCommand.Run
// ---------------------------------------------------------------------------

func TestPackageCommandRun_noArgs(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "Configuration filename is required") {
		t.Fatalf("unexpected stderr: %s", errBuf.String())
	}
}

func TestPackageCommandRun_badFlag(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"--unknown-flag-xyz"})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
}

func TestPackageCommandRun_nonExistentConfig(t *testing.T) {
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"/nonexistent/config.hcl"})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "Failed to read config") {
		t.Fatalf("unexpected stderr: %s", errBuf.String())
	}
}

func TestPackageCommandRun_validConfigNoProviders(t *testing.T) {
	// Chdir to a temp dir so the output bundle zip is created there.
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(origDir) })

	cfgFile := filepath.Join(workDir, "test.hcl")
	if err := os.WriteFile(cfgFile, []byte(`terraform { version = "1.9.0" }`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Serve a minimal valid zip for the core Terraform download.
	zipBytes := makeZipBytes(t, map[string]string{"terraform": "fake-binary"})
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	origReleaseHost := releaseHost
	releaseHost = ts.URL
	t.Cleanup(func() { releaseHost = origReleaseHost })

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", cfgFile})
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d; stderr: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "All done!") {
		t.Fatalf("expected 'All done!' in output, got: %s", out.String())
	}
}

func TestPackageCommandRun_coreDownloadFails(t *testing.T) {
	workDir := t.TempDir()
	cfgFile := filepath.Join(workDir, "test.hcl")
	if err := os.WriteFile(cfgFile, []byte(`terraform { version = "1.9.0" }`), 0o644); err != nil {
		t.Fatal(err)
	}

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	origReleaseHost := releaseHost
	releaseHost = ts.URL
	t.Cleanup(func() { releaseHost = origReleaseHost })

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", cfgFile})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "Failed to fetch core package") {
		t.Fatalf("unexpected stderr: %s", errBuf.String())
	}
}

func TestPackageCommandRun_withPluginDir(t *testing.T) {
	// Run happy path with -plugin-dir flag and a local provider binary present.
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(origDir) })

	// Build a local provider binary in a custom plugin dir.
	localRoot := buildLocalPluginDir(t, "registry.terraform.io", "hashicorp", "aws", "5.0.0", "linux", "amd64")

	cfgFile := filepath.Join(workDir, "test.hcl")
	cfgContent := fmt.Sprintf(`
terraform { version = "1.9.0" }
providers {
  aws = {
    versions = ["5.0.0"]
  }
}
`)
	if err := os.WriteFile(cfgFile, []byte(cfgContent), 0o644); err != nil {
		t.Fatal(err)
	}

	zipBytes := makeZipBytes(t, map[string]string{"terraform": "fake-binary"})
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	origReleaseHost := releaseHost
	releaseHost = ts.URL
	t.Cleanup(func() { releaseHost = origReleaseHost })

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", "-plugin-dir", localRoot, cfgFile})
	if code != 0 {
		t.Fatalf("expected exit code 0, got %d; stderr: %s", code, errBuf.String())
	}
}

// ---------------------------------------------------------------------------
// installProviders
// ---------------------------------------------------------------------------

func TestInstallProviders_empty(t *testing.T) {
	workDir := t.TempDir()
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if err := cmd.installProviders(workDir, cfg, "linux", "amd64", ".plugins"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestInstallProviders_localBinary(t *testing.T) {
	workDir := t.TempDir()
	localRoot := buildLocalPluginDir(t, "registry.terraform.io", "hashicorp", "aws", "5.0.0", "linux", "amd64")

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"5.0.0"}},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if err := cmd.installProviders(workDir, cfg, "linux", "amd64", localRoot); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	expectedBin := filepath.Join(workDir, "plugins",
		"registry.terraform.io", "hashicorp", "aws",
		"5.0.0", "linux_amd64", "terraform-provider-aws")
	if _, err := os.Stat(expectedBin); err != nil {
		t.Fatalf("expected provider binary to be installed at %s: %v", expectedBin, err)
	}
}

func TestInstallProviders_remoteProvider(t *testing.T) {
	workDir := t.TempDir()

	// Empty plugin dir ensures no local binary is found.
	emptyRoot := t.TempDir()

	providerZipBytes := makeZipBytes(t, map[string]string{
		"terraform-provider-myprovider_v1.0.0_x5": "fake binary",
	})

	// tsURL is set before any requests are processed (handler captures by pointer).
	var tsURL *url.URL
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/versions"):
			io.WriteString(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
		case strings.Contains(r.URL.Path, "/download/"):
			json.NewEncoder(w).Encode(map[string]string{
				"download_url": "https://" + tsURL.Host + "/provider.zip",
			})
		default:
			w.Header().Set("Content-Type", "application/zip")
			w.Write(providerZipBytes)
		}
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)
	parsed, _ := url.Parse(ts.URL)
	tsURL = parsed

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"myprovider": {
				Versions: []string{"1.0.0"},
				Source:   fmt.Sprintf("%s/testns/myprovider", tsURL.Host),
			},
		},
	}

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if err := cmd.installProviders(workDir, cfg, "linux", "amd64", emptyRoot); err != nil {
		t.Fatalf("unexpected error: %s; stderr: %s", err, errBuf.String())
	}
}

func TestInstallProviders_dedup(t *testing.T) {
	// Two constraints that both resolve to the same version trigger dedup.
	workDir := t.TempDir()

	emptyRoot := t.TempDir()

	providerZipBytes := makeZipBytes(t, map[string]string{
		"terraform-provider-myprovider_v1.0.0_x5": "fake binary",
	})

	var tsURL *url.URL
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/versions"):
			io.WriteString(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
		case strings.Contains(r.URL.Path, "/download/"):
			json.NewEncoder(w).Encode(map[string]string{
				"download_url": "https://" + tsURL.Host + "/provider.zip",
			})
		default:
			w.Header().Set("Content-Type", "application/zip")
			w.Write(providerZipBytes)
		}
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)
	parsed, _ := url.Parse(ts.URL)
	tsURL = parsed

	// Two version constraints that both select 1.0.0 => second is a dedup.
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"myprovider": {
				Versions: []string{"1.0.0", ">= 1.0.0"},
				Source:   fmt.Sprintf("%s/testns/myprovider", tsURL.Host),
			},
		},
	}

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if err := cmd.installProviders(workDir, cfg, "linux", "amd64", emptyRoot); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if !strings.Contains(out.String(), "previously-installed") {
		t.Fatalf("expected dedup message; got: %s", out.String())
	}
}

// ---------------------------------------------------------------------------
// installProviders error paths
// ---------------------------------------------------------------------------

func TestInstallProviders_invalidSource(t *testing.T) {
	workDir := t.TempDir()
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			// "a/b/c/d" has too many parts and will fail parseProviderSource.
			"aws": {Versions: []string{"1.0.0"}, Source: "a/b/c/d"},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", ".plugins")
	if err == nil {
		t.Fatal("expected error for invalid source")
	}
	if !strings.Contains(err.Error(), "invalid provider source string") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestInstallProviders_invalidConstraint(t *testing.T) {
	workDir := t.TempDir()
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"!invalid!"}},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	if err := cmd.installProviders(workDir, cfg, "linux", "amd64", ".plugins"); err == nil {
		t.Fatal("expected error for invalid constraint")
	}
}

func TestInstallProviders_resolveVersionError(t *testing.T) {
	workDir := t.TempDir()

	emptyRoot := t.TempDir()

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"myprovider": {
				Versions: []string{"1.0.0"},
				Source:   fmt.Sprintf("%s/testns/myprovider", tsURL.Host),
			},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", emptyRoot)
	if err == nil {
		t.Fatal("expected error for failed version resolution")
	}
	if !strings.Contains(err.Error(), "could not retrieve") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestInstallProviders_downloadError(t *testing.T) {
	workDir := t.TempDir()

	emptyRoot := t.TempDir()

	// Version query succeeds but the download endpoint returns 404.
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/versions") {
			io.WriteString(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"myprovider": {
				Versions: []string{"1.0.0"},
				Source:   fmt.Sprintf("%s/testns/myprovider", tsURL.Host),
			},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", emptyRoot)
	if err == nil {
		t.Fatal("expected error for failed download")
	}
	if !strings.Contains(err.Error(), "error while installing") {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// findLocalProviderBinary additional paths
// ---------------------------------------------------------------------------

func TestFindLocalProviderBinary_invalidConstraint(t *testing.T) {
	root := t.TempDir()
	src := providerSource{Host: "example.com", Namespace: "ns", Type: "mytype"}
	_, found := findLocalProviderBinary(os.DirFS(root), src, "!invalid!", "linux", "amd64")
	if found {
		t.Fatal("expected not found for invalid constraint")
	}
}

func TestFindLocalProviderBinary_nonDirEntryInVersionsDir(t *testing.T) {
	root := t.TempDir()
	versionsDir := filepath.Join(root, "example.com", "ns", "mytype")
	if err := os.MkdirAll(versionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Plain file in versionsDir — should be skipped (not a dir).
	if err := os.WriteFile(filepath.Join(versionsDir, "notadir.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A real version dir with a valid binary.
	binDir := filepath.Join(versionsDir, "1.0.0", "linux_amd64")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "terraform-provider-mytype"), []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	src := providerSource{Host: "example.com", Namespace: "ns", Type: "mytype"}
	bin, found := findLocalProviderBinary(os.DirFS(root), src, "1.0.0", "linux", "amd64")
	if !found {
		t.Fatal("expected binary to be found despite non-dir entry")
	}
	if !strings.HasSuffix(bin, "terraform-provider-mytype") {
		t.Fatalf("unexpected binary: %s", bin)
	}
}

func TestFindLocalProviderBinary_dirEntryInBinaryDir(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "example.com", "ns", "mytype", "1.0.0", "linux_amd64")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A subdirectory in the binary dir — should be skipped.
	if err := os.MkdirAll(filepath.Join(binDir, "asubdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A valid binary.
	if err := os.WriteFile(filepath.Join(binDir, "terraform-provider-mytype"), []byte("fake"), 0o755); err != nil {
		t.Fatal(err)
	}

	src := providerSource{Host: "example.com", Namespace: "ns", Type: "mytype"}
	bin, found := findLocalProviderBinary(os.DirFS(root), src, "1.0.0", "linux", "amd64")
	if !found {
		t.Fatal("expected binary to be found despite subdir entry")
	}
	if !strings.HasSuffix(bin, "terraform-provider-mytype") {
		t.Fatalf("unexpected binary: %s", bin)
	}
}

// ---------------------------------------------------------------------------
// getJSON client.Do error
// ---------------------------------------------------------------------------

func TestGetJSON_clientDoError(t *testing.T) {
	// Start a server, grab its URL, then close it so the connection is refused.
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	tsURL := ts.URL
	ts.Close()

	var result interface{}
	err := getJSON(context.Background(), tsURL, &result)
	if err == nil {
		t.Fatal("expected error when server is closed")
	}
}

// ---------------------------------------------------------------------------
// copyFile dst open error
// ---------------------------------------------------------------------------

func TestCopyFile_dstOpenError(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Create a read-only directory so dst cannot be created there.
	roDir := filepath.Join(dir, "readonly")
	if err := os.MkdirAll(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(roDir, "dst.txt")
	err := copyFile(os.DirFS(filepath.Dir(src)), filepath.Base(src), dst)
	if err == nil {
		t.Fatal("expected error when dst directory is not writable")
	}
}

// ---------------------------------------------------------------------------
// PackageCommand.Run installProviders error path
// ---------------------------------------------------------------------------

func TestPackageCommandRun_installProvidersError(t *testing.T) {
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	workDir := t.TempDir()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(origDir) })

	// Core download serves a valid zip.
	zipBytes := makeZipBytes(t, map[string]string{"terraform": "fake"})
	coreTS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer coreTS.Close()

	origReleaseHost := releaseHost
	releaseHost = coreTS.URL
	t.Cleanup(func() { releaseHost = origReleaseHost })

	// Provider registry returns 404 to trigger installProviders error.
	provTS := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer provTS.Close()
	useTestDistributionTransport(t, provTS.Client().Transport)
	provTSURL, _ := url.Parse(provTS.URL)

	// Empty plugin dir so no local binary is found.
	emptyRoot := t.TempDir()

	cfgContent := fmt.Sprintf(`
terraform { version = "1.9.0" }
providers {
  myprovider = {
    versions = ["1.0.0"]
    source   = "%s/testns/myprovider"
  }
}
`, provTSURL.Host)
	cfgFile := filepath.Join(workDir, "test.hcl")
	if err := os.WriteFile(cfgFile, []byte(cfgContent), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", "-plugin-dir", emptyRoot, cfgFile})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d; stderr: %s", code, errBuf.String())
	}
}

// ---------------------------------------------------------------------------
// Permission-based error paths (skipped when running as root)
// ---------------------------------------------------------------------------

func TestInstallProviders_mkdirError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	// Make workDir non-writable so os.MkdirAll(pluginsRoot) fails.
	workDir := t.TempDir()
	if err := os.Chmod(workDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(workDir, 0o755) })

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"1.0.0"}},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", ".plugins")
	if err == nil {
		t.Fatal("expected error when workDir is not writable")
	}
	if !strings.Contains(err.Error(), "failed to create plugin root directory") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestPackageCommandRun_zipDirError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	// Create a temp dir that will serve as cwd; make it non-writable after chdir
	// so zipDir fails when creating the output bundle file.
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	roDir := t.TempDir()
	if err := os.Chdir(roDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(origDir) })

	// Remove write permission from cwd.
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(roDir, 0o755) })

	// Write config to the original dir (still writable).
	cfgFile := filepath.Join(origDir, "zipdir_error_test.hcl")
	if err := os.WriteFile(cfgFile, []byte(`terraform { version = "1.9.0" }`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(cfgFile) })

	zipBytes := makeZipBytes(t, map[string]string{"terraform": "fake"})
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Write(zipBytes)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	origReleaseHost := releaseHost
	releaseHost = ts.URL
	t.Cleanup(func() { releaseHost = origReleaseHost })

	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	code := cmd.Run([]string{"-os", "linux", "-arch", "amd64", cfgFile})
	if code != 1 {
		t.Fatalf("expected exit code 1, got %d; stderr: %s", code, errBuf.String())
	}
}

func TestExtractZip_openFileError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	// Create a zip with a file at root level.
	zipBytes := makeZipBytes(t, map[string]string{"file.txt": "hello"})
	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tmpFile.Write(zipBytes); err != nil {
		t.Fatal(err)
	}
	tmpFile.Close()

	// Make destDir non-writable so os.OpenFile fails.
	destDir := t.TempDir()
	if err := os.Chmod(destDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(destDir, 0o755) })

	err = extractZip(tmpFile.Name(), destDir)
	if err == nil {
		t.Fatal("expected error when destDir is not writable")
	}
}

func TestExtractZip_mkdirDirEntryError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	// Zip contains a directory entry; destDir is non-writable.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "subdir/"}
	hdr.SetMode(0o755 | os.ModeDir)
	if _, err := w.CreateHeader(hdr); err != nil {
		t.Fatal(err)
	}
	w.Close()

	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Write(buf.Bytes())
	tmpFile.Close()

	destDir := t.TempDir()
	if err := os.Chmod(destDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(destDir, 0o755) })

	if err := extractZip(tmpFile.Name(), destDir); err == nil {
		t.Fatal("expected error when destDir is not writable")
	}
}

func TestExtractZip_mkdirParentError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	// Zip with a nested file; non-writable destDir means MkdirAll for the
	// parent path (destDir/nested) fails.
	zipBytes := makeZipBytes(t, map[string]string{"nested/file.txt": "hello"})
	tmpFile, err := os.CreateTemp(t.TempDir(), "test-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	tmpFile.Write(zipBytes)
	tmpFile.Close()

	destDir := t.TempDir()
	if err := os.Chmod(destDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(destDir, 0o755) })

	if err := extractZip(tmpFile.Name(), destDir); err == nil {
		t.Fatal("expected error when destDir is not writable")
	}
}

func TestInstallProviders_localBinaryMkdirError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	workDir := t.TempDir()

	localRoot := buildLocalPluginDir(t, "registry.terraform.io", "hashicorp", "aws", "5.0.0", "linux", "amd64")

	// Create pluginsRoot (writable) then registry.terraform.io host dir as
	// non-writable so MkdirAll(targetDir) fails when trying to mkdir "hashicorp".
	pluginsRoot := filepath.Join(workDir, "plugins")
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	hostDir := filepath.Join(pluginsRoot, "registry.terraform.io")
	if err := os.Mkdir(hostDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(hostDir, 0o755) })

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"5.0.0"}},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", localRoot)
	if err == nil {
		t.Fatal("expected error when plugin target dir can't be created")
	}
	if !strings.Contains(err.Error(), "failed creating provider target directory") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestInstallProviders_copyFileError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	workDir := t.TempDir()

	localRoot := buildLocalPluginDir(t, "registry.terraform.io", "hashicorp", "aws", "5.0.0", "linux", "amd64")

	// Pre-create the entire targetDir path: parent dirs writable, targetDir
	// itself non-writable so MkdirAll is a no-op but copyFile fails.
	parentDir := filepath.Join(workDir, "plugins",
		"registry.terraform.io", "hashicorp", "aws", "5.0.0")
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(parentDir, "linux_amd64")
	if err := os.Mkdir(targetDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(targetDir, 0o755) })

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"5.0.0"}},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", localRoot)
	if err == nil {
		t.Fatal("expected error when targetDir is not writable")
	}
	if !strings.Contains(err.Error(), "failed copying local provider") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestInstallProviders_remoteMkdirError(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("skipping permission test when running as root")
	}
	workDir := t.TempDir()

	emptyRoot := t.TempDir()

	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/versions") {
			io.WriteString(w, `{"versions":[{"version":"1.0.0","platforms":[{"os":"linux","arch":"amd64"}]}]}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	useTestDistributionTransport(t, ts.Client().Transport)

	tsURL, _ := url.Parse(ts.URL)

	// Create pluginsRoot writable, then host dir non-writable.
	pluginsRoot := filepath.Join(workDir, "plugins")
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	hostDir := filepath.Join(pluginsRoot, tsURL.Host)
	if err := os.Mkdir(hostDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(hostDir, 0o755) })

	cfg := &Config{
		Terraform: CoreConfig{Version: "1.9.0"},
		Providers: map[string]ProviderConfig{
			"myprovider": {
				Versions: []string{"1.0.0"},
				Source:   fmt.Sprintf("%s/testns/myprovider", tsURL.Host),
			},
		},
	}
	var out, errBuf bytes.Buffer
	cmd := &PackageCommand{ui: &stdioUI{out: &out, err: &errBuf}}
	err := cmd.installProviders(workDir, cfg, "linux", "amd64", emptyRoot)
	if err == nil {
		t.Fatal("expected error when remote plugin target dir can't be created")
	}
	if !strings.Contains(err.Error(), "failed creating provider target directory") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestExtractZipPreservesExistingFiles(t *testing.T) {
	destDir := t.TempDir()
	existing := filepath.Join(destDir, "terraform")
	if err := os.WriteFile(existing, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := makeTestZip(t, map[string]string{"terraform": "replacement"})
	if err := extractZip(archive, destDir); !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing file error, got %v", err)
	}
	content, err := os.ReadFile(existing)
	if err != nil || string(content) != "existing" {
		t.Fatalf("extraction changed the existing file: %q, %v", content, err)
	}
}

func TestZipDirPreservesOutputSymlinkTarget(t *testing.T) {
	srcDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(srcDir, "tofu"), []byte("binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	destDir := t.TempDir()
	target := filepath.Join(destDir, "target")
	if err := os.WriteFile(target, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(destDir, "bundle.zip")
	if err := os.Symlink(target, archive); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := zipDir(srcDir, archive); err != nil {
		t.Fatal(err)
	}
	if !containsName(zipFileNames(t, archive), "tofu") {
		t.Fatal("output archive does not contain the bundled binary")
	}
	content, err := os.ReadFile(target)
	if err != nil || string(content) != "existing" {
		t.Fatalf("writing the archive changed the symlink target: %q, %v", content, err)
	}
}

func TestExtractZipRejectsPathsOutsideDestination(t *testing.T) {
	destDir := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(destDir, "linked")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	archive := makeTestZip(t, map[string]string{"linked/file.txt": "archive content"})
	if err := extractZip(archive, destDir); err == nil {
		t.Fatal("extraction accepted a destination outside its root")
	}
	if _, err := os.Stat(filepath.Join(outside, "file.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("extraction wrote outside its root: %v", err)
	}
}

func TestLocalProviderLookupStaysInsidePluginDirectory(t *testing.T) {
	outside := buildLocalPluginDir(t, "example.com", "myorg", "myprovider", "1.2.3", "linux", "amd64")
	inside := t.TempDir()
	if err := os.Symlink(filepath.Join(outside, "example.com"), filepath.Join(inside, "example.com")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	root, err := os.OpenRoot(inside)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	src := providerSource{Host: "example.com", Namespace: "myorg", Type: "myprovider"}
	if bin, found := findLocalProviderBinary(root.FS(), src, "1.2.3", "linux", "amd64"); found {
		t.Errorf("found a provider outside the plugin root: %s", bin)
	}
}
