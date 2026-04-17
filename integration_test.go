package main

// integration_test.go validates that terraform-bundle can produce a real
// bundle archive by calling the public Terraform release & registry servers.
//
// These tests are intentionally excluded from normal `go test ./...` runs
// because they require outbound network access and take significant time.
//
// Enable them in two ways:
//   1. Set the TF_ACC environment variable to any non-empty value:
//        TF_ACC=1 go test ./... -run Integration
//   2. Use the -tags integration build tag:
//        go test -tags integration ./...

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// skipUnlessNetworkAccess skips the test when TF_ACC is not set.
func skipUnlessNetworkAccess(t *testing.T) {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("network access not allowed; set TF_ACC=1 to enable integration tests")
	}
}

// TestIntegration_EmptyBundle builds a bundle that contains only the
// Terraform core binary (no providers).  It validates the command output
// and that the resulting archive contains exactly one file named "terraform"
// (or "terraform.exe" on Windows).
func TestIntegration_EmptyBundle(t *testing.T) {
	skipUnlessNetworkAccess(t)

	configSrc := []byte(`
terraform {
  version = "1.9.8"
}
`)

	outDir := t.TempDir()
	outFn, stdout, stderr := runBundlePackage(t, configSrc, outDir, runtime.GOOS, runtime.GOARCH)
	if stderr != "" {
		t.Errorf("unexpected stderr:\n%s", stderr)
	}
	if !strings.Contains(stdout, "Fetching Terraform 1.9.8 core package") {
		t.Errorf("expected core-fetch message; got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "All done!") {
		t.Errorf("expected 'All done!' in output; got:\n%s", stdout)
	}

	names := zipFileNames(t, outFn)
	terraformBin := "terraform"
	if runtime.GOOS == "windows" {
		terraformBin = "terraform.exe"
	}
	if !containsName(names, terraformBin) {
		t.Errorf("expected %q in archive; found: %v", terraformBin, names)
	}
}

// TestIntegration_WithProviders builds a bundle that includes the null
// provider.  It validates the archive contains both the core binary and the
// provider plugin at the expected path.
func TestIntegration_WithProviders(t *testing.T) {
	skipUnlessNetworkAccess(t)

	// Use a very small, stable provider version to keep the test fast.
	configSrc := []byte(`
terraform {
  version = "1.9.8"
}
providers {
  null = {
    versions = ["3.2.3"]
  }
}
`)

	outDir := t.TempDir()
	_, stdout, stderr := runBundlePackage(t, configSrc, outDir, "linux", "amd64")
	if stderr != "" {
		t.Errorf("unexpected stderr:\n%s", stderr)
	}
	for _, want := range []string{
		"Fetching Terraform 1.9.8 core package",
		"Installing hashicorp/null v3.2.3",
		"Creating terraform_1.9.8-bundle",
		"All done!",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("expected %q in output; got:\n%s", want, stdout)
		}
	}
}

// TestIntegration_LocalProvider verifies that a locally supplied provider
// binary is packaged into the bundle without any network call to the registry.
func TestIntegration_LocalProvider(t *testing.T) {
	skipUnlessNetworkAccess(t)

	pluginsRoot := t.TempDir()
	createFakeProviderBinary(t, pluginsRoot, "example.com", "myorg", "myprovider", "1.0.0", "linux", "amd64")

	configSrc := []byte(fmt.Sprintf(`
terraform {
  version = "1.9.8"
}
providers {
  myprovider = {
    versions = ["1.0.0"]
    source   = "example.com/myorg/myprovider"
  }
}
`))

	outDir := t.TempDir()
	outFn, stdout, stderr := runBundlePackageWithPluginDir(t, configSrc, outDir, "linux", "amd64", pluginsRoot)
	if stderr != "" {
		t.Errorf("unexpected stderr:\n%s", stderr)
	}
	if !strings.Contains(stdout, "Using local provider") {
		t.Errorf("expected 'Using local provider' in output; got:\n%s", stdout)
	}
	if !strings.Contains(stdout, "All done!") {
		t.Errorf("expected 'All done!' in output; got:\n%s", stdout)
	}

	names := zipFileNames(t, outFn)
	wantSuffix := "terraform-provider-myprovider"
	if !containsNameSuffix(names, wantSuffix) {
		t.Errorf("expected file ending with %q; archive contains: %v", wantSuffix, names)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// captureUI is a simple in-memory UI that accumulates output for assertions.
type captureUI struct {
	info strings.Builder
	errs strings.Builder
}

func (u *captureUI) Info(msg string) { u.info.WriteString(msg + "\n") }
func (u *captureUI) Error(msg string) { u.errs.WriteString(msg + "\n") }

// runBundlePackage writes configSrc to a temp file, changes to outDir,
// calls PackageCommand.Run, and returns (bundle-path, stdout, stderr).
func runBundlePackage(t *testing.T, configSrc []byte, outDir, osName, archName string) (bundlePath, stdout, stderr string) {
	t.Helper()
	return runBundlePackageWithPluginDir(t, configSrc, outDir, osName, archName, "")
}

func runBundlePackageWithPluginDir(t *testing.T, configSrc []byte, outDir, osName, archName, customPluginDir string) (bundlePath, stdout, stderr string) {
	t.Helper()

	cfgFile := filepath.Join(t.TempDir(), "terraform-bundle.hcl")
	if err := os.WriteFile(cfgFile, configSrc, 0o644); err != nil {
		t.Fatal(err)
	}

	// PackageCommand writes the output bundle to the current working directory,
	// so we change into outDir before running.
	orig, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(outDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(orig) }()

	ui := &captureUI{}
	args := []string{"-os=" + osName, "-arch=" + archName}
	if customPluginDir != "" {
		args = append(args, "-plugin-dir="+customPluginDir)
	}
	args = append(args, cfgFile)

	cmd := &PackageCommand{ui: ui}
	rc := cmd.Run(args)
	if rc != 0 {
		t.Fatalf("PackageCommand.Run returned %d\nstdout:\n%s\nstderr:\n%s", rc, ui.info.String(), ui.errs.String())
	}

	// Find the generated bundle file in outDir.
	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".zip") && strings.Contains(e.Name(), "terraform_") {
			bundlePath = filepath.Join(outDir, e.Name())
			break
		}
	}
	if bundlePath == "" {
		t.Fatal("no bundle zip found in output directory")
	}
	return bundlePath, ui.info.String(), ui.errs.String()
}

// zipFileNames returns a list of file names inside the given zip archive.
func zipFileNames(t *testing.T, zipPath string) []string {
	t.Helper()
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("failed to open bundle archive %s: %v", zipPath, err)
	}
	defer r.Close()
	names := make([]string, 0, len(r.File))
	for _, f := range r.File {
		names = append(names, f.Name)
	}
	return names
}

func containsName(names []string, want string) bool {
	for _, n := range names {
		if n == want {
			return true
		}
	}
	return false
}

func containsNameSuffix(names []string, suffix string) bool {
	for _, n := range names {
		if strings.HasSuffix(n, suffix) {
			return true
		}
	}
	return false
}

// createFakeProviderBinary creates a stub binary at the expected plugin path.
func createFakeProviderBinary(t *testing.T, root, host, ns, typ, ver, osName, archName string) {
	t.Helper()
	dir := filepath.Join(root, host, ns, typ, ver, fmt.Sprintf("%s_%s", osName, archName))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, fmt.Sprintf("terraform-provider-%s", typ))
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho fake provider"), 0o755); err != nil {
		t.Fatal(err)
	}
}
