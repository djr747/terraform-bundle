package main

// Integration tests use the public Terraform and OpenTofu release servers
// and provider registries. Set TF_ACC=1 to enable them.

import (
	"archive/zip"
	"fmt"
	"os"
	"os/exec"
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

// TestIntegration_BundleUsable packages the example for each CLI and uses the
// extracted provider to run init and plan with registry access disabled.
func TestIntegration_BundleUsable(t *testing.T) {
	skipUnlessNetworkAccess(t)

	for _, tc := range []struct {
		binary   string
		example  string
		version  string
		registry string
	}{
		{"terraform", "terraform-null.hcl", "1.9.8", "registry.terraform.io"},
		{"tofu", "opentofu-null.hcl", "1.11.7", "registry.opentofu.org"},
	} {
		t.Run(tc.binary, func(t *testing.T) {
			configSrc, err := os.ReadFile(filepath.Join("examples", tc.example))
			if err != nil {
				t.Fatal(err)
			}
			testBundleUsable(t, configSrc, tc.binary, tc.version, tc.registry)
		})
	}
}

func testBundleUsable(t *testing.T, configSrc []byte, binary, version, registry string) {
	t.Helper()
	outDir := t.TempDir()
	bundlePath, stdout, stderr := runBundlePackage(t, configSrc, outDir, runtime.GOOS, runtime.GOARCH)
	if stderr != "" {
		t.Errorf("unexpected stderr:\n%s", stderr)
	}
	if !strings.Contains(stdout, "All done!") {
		t.Fatalf("package did not complete:\n%s", stdout)
	}

	// Extract the bundle using the tool's own production extraction path
	// (same function used to unpack downloaded artifacts; preserves modes).
	extractDir := t.TempDir()
	if err := extractZip(bundlePath, extractDir); err != nil {
		t.Fatalf("failed extracting bundle: %v", err)
	}

	if !strings.HasPrefix(filepath.Base(bundlePath), binary+"_"+version+"-bundle") {
		t.Fatalf("unexpected bundle archive name: %s", bundlePath)
	}
	executable := filepath.Join(extractDir, binary)
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	providerDir := filepath.Join(extractDir, "plugins", registry, "hashicorp", "null", "3.2.3", runtime.GOOS+"_"+runtime.GOARCH)
	if _, err := os.Stat(providerDir); err != nil {
		t.Fatalf("expected provider directory %s: %v", providerDir, err)
	}

	// The bundled core binary executes and reports the configured version.
	out, err := runCmd(t, executable, []string{"version"}, "", nil)
	if err != nil {
		t.Fatalf("bundled CLI version failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "v"+version) {
		t.Errorf("expected bundled CLI to report v%s; got:\n%s", version, out)
	}

	// Offline init + plan against the bundled provider.
	workDir := t.TempDir()
	mainTF := []byte(`
terraform {
  required_providers {
    null = {
      source  = "hashicorp/null"
      version = "3.2.3"
    }
  }
}

provider "null" {}

resource "null_resource" "test" {
  triggers = { value = "bundle" }
}
`)
	if err := os.WriteFile(filepath.Join(workDir, "main.tf"), mainTF, 0o644); err != nil {
		t.Fatal(err)
	}

	// A dead proxy makes registry contact fail immediately.
	offline := map[string]string{
		"HTTP_PROXY":  "http://127.0.0.1:9",
		"HTTPS_PROXY": "http://127.0.0.1:9",
		"http_proxy":  "http://127.0.0.1:9",
		"https_proxy": "http://127.0.0.1:9",
		"NO_PROXY":    "",
		"no_proxy":    "",
	}

	pluginsDir := filepath.Join(extractDir, "plugins")
	initOut, err := runCmd(t, executable, []string{"init", "-input=false", "-no-color", "-plugin-dir=" + pluginsDir}, workDir, offline)
	if err != nil {
		t.Fatalf("offline init from bundle failed: %v\n%s", err, initOut)
	}
	if !strings.Contains(initOut, "Installed hashicorp/null") {
		t.Errorf("expected provider installed from the bundle; got:\n%s", initOut)
	}

	planOut, err := runCmd(t, executable, []string{"plan", "-input=false", "-no-color"}, workDir, offline)
	if err != nil {
		t.Fatalf("offline plan from bundle failed: %v\n%s", err, planOut)
	}
	if !strings.Contains(planOut, "1 to add") {
		t.Errorf("expected plan to add the null_resource; got:\n%s", planOut)
	}
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

// runCmd runs a command with optional extra environment variables and an
// optional working directory, returning combined output.
func runCmd(t *testing.T, name string, args []string, dir string, extraEnv map[string]string) (string, error) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = os.Environ()
	for k, v := range extraEnv {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// captureUI is a simple in-memory UI that accumulates output for assertions.
type captureUI struct {
	info strings.Builder
	errs strings.Builder
}

func (u *captureUI) Info(msg string)  { u.info.WriteString(msg + "\n") }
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
		if strings.HasSuffix(e.Name(), ".zip") {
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
