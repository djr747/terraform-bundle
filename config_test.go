package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseProviderSourceHostValidation(t *testing.T) {
	bad := []string{
		"../a/b",              // traversal segment in host
		"a..b/x/y",            // empty label between dots
		"example.com./x/y",    // trailing dot -> empty label
		".x.com/ns/type",      // leading dot -> empty label
		"-bad/x/y",            // label cannot start with hyphen
		"example.com:/x/y",    // empty port
		"example.com:abc/x/y", // non-numeric port
		":/x/y",               // host is only a colon
		"1:2:3/x/y",           // multiple colons
	}
	for _, src := range bad {
		if _, err := parseProviderSource("test", src, terraformRegistry); err == nil {
			t.Errorf("parseProviderSource(%q): expected error, got nil", src)
		}
	}
	good := []string{
		"example.com/x/y",
		"localhost/x/y",
		"127.0.0.1:8443/x/y",
		"my-registry.internal:443/x/y",
		"registry.terraform.io/hashicorp/null",
	}
	for _, src := range good {
		if _, err := parseProviderSource("test", src, terraformRegistry); err != nil {
			t.Errorf("parseProviderSource(%q): unexpected error: %v", src, err)
		}
	}
}

func TestLoadConfigValid(t *testing.T) {
	src := []byte(`
terraform {
  version = "1.8.5"
}
providers {
  aws = {
    versions = ["~> 5.0"]
  }
  custom = {
    versions = ["0.1.0"]
    source = "example.com/myorg/custom"
  }
}
`)

	cfg, err := LoadConfig(src, "test.hcl")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}

	if cfg.Terraform.Version != "1.8.5" {
		t.Fatalf("unexpected terraform version: %q", cfg.Terraform.Version)
	}
	if len(cfg.Providers) != 2 {
		t.Fatalf("expected 2 providers, got %d", len(cfg.Providers))
	}
}

func TestLoadConfigRejectsPre013(t *testing.T) {
	src := []byte(`terraform { version = "0.12.31" }`)

	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatalf("expected error")
	}
}

func TestParseProviderSourceDefaults(t *testing.T) {
	s, err := parseProviderSource("aws", "", terraformRegistry)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if s.Host != "registry.terraform.io" || s.Namespace != "hashicorp" || s.Type != "aws" {
		t.Fatalf("unexpected source: %#v", s)
	}
}

// ---------------------------------------------------------------------------
// LoadConfigFile
// ---------------------------------------------------------------------------

func TestLoadConfigFile_validFile(t *testing.T) {
	src := []byte(`
terraform {
  version = "1.9.0"
}
`)
	dir := t.TempDir()
	f := filepath.Join(dir, "test.hcl")
	if err := os.WriteFile(f, src, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfigFile(f)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if cfg.Terraform.Version != "1.9.0" {
		t.Fatalf("unexpected version: %q", cfg.Terraform.Version)
	}
}

func TestLoadConfigFile_missingFile(t *testing.T) {
	_, err := LoadConfigFile("/nonexistent/path/test.hcl")
	if err == nil {
		t.Fatal("expected error for missing file")
	}
}

// ---------------------------------------------------------------------------
// LoadConfig additional branches
// ---------------------------------------------------------------------------

func TestLoadConfig_invalidHCL(t *testing.T) {
	src := []byte(`this is not valid hcl {{{`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for invalid HCL")
	}
}

func TestLoadConfig_duplicateTerraformBlock(t *testing.T) {
	src := []byte(`
terraform { version = "1.9.0" }
terraform { version = "1.8.0" }
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for duplicate terraform blocks")
	}
	if !strings.Contains(err.Error(), "must appear only once") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_missingTerraformVersion(t *testing.T) {
	src := []byte(`terraform {}`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error when terraform.version missing")
	}
	if !strings.Contains(err.Error(), "terraform.version is required") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_nonStringTerraformVersion(t *testing.T) {
	// numeric literal causes "must be a string" from literalString
	src := []byte(`terraform { version = 123 }`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for non-string terraform version")
	}
	if !strings.Contains(err.Error(), "terraform.version") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_variableInTerraformVersion(t *testing.T) {
	// scope traversal evaluated with nil context produces diags error
	src := []byte(`terraform { version = some_variable }`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for variable reference in terraform version")
	}
}

// ---------------------------------------------------------------------------
// decodeProviderConfig error paths via LoadConfig
// ---------------------------------------------------------------------------

func TestLoadConfig_providerNotObject(t *testing.T) {
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = "string_value"
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error when provider config is not an object")
	}
	if !strings.Contains(err.Error(), "provider config must be an object") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_providerVersionsNotList(t *testing.T) {
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = {
    versions = "not_a_list"
  }
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error when versions is not a list")
	}
	if !strings.Contains(err.Error(), "versions") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_providerSourceNotString(t *testing.T) {
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = {
    versions = ["1.0.0"]
    source   = 123
  }
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error when source is not a string")
	}
	if !strings.Contains(err.Error(), "source must be a string") {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// validate() direct calls
// ---------------------------------------------------------------------------

func TestValidate_emptyVersion(t *testing.T) {
	cfg := &Config{Terraform: CoreConfig{Version: ""}}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for empty version")
	}
	if !strings.Contains(err.Error(), "terraform.version is required") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestValidate_invalidVersionFormat(t *testing.T) {
	cfg := &Config{Terraform: CoreConfig{Version: "not-a-valid-version!!!"}}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for invalid version format")
	}
	if !strings.Contains(err.Error(), "terraform.version") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestValidate_pre013Version(t *testing.T) {
	cfg := &Config{Terraform: CoreConfig{Version: "0.12.0"}}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for pre-0.13 version")
	}
	if !strings.Contains(err.Error(), "v0.13") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestValidate_emptyProviderVersions(t *testing.T) {
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.0.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{}},
		},
	}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for empty provider versions")
	}
	if !strings.Contains(err.Error(), "required \"versions\" argument not found") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestValidate_invalidVersionConstraint(t *testing.T) {
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.0.0"},
		Providers: map[string]ProviderConfig{
			"aws": {Versions: []string{"!invalid!"}},
		},
	}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for invalid version constraint")
	}
}

func TestValidate_invalidProviderSource(t *testing.T) {
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.0.0"},
		Providers: map[string]ProviderConfig{
			"aws": {
				Versions: []string{"1.0.0"},
				Source:   "a/b/c/d", // too many parts
			},
		},
	}
	err := cfg.validate()
	if err == nil {
		t.Fatal("expected error for invalid provider source")
	}
}

func TestValidate_nilProviders(t *testing.T) {
	cfg := &Config{
		Terraform: CoreConfig{Version: "1.0.0"},
		Providers: nil,
	}
	err := cfg.validate()
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if cfg.Providers == nil {
		t.Fatal("expected Providers to be initialized after validate")
	}
}

// ---------------------------------------------------------------------------
// parseProviderSource additional paths
// ---------------------------------------------------------------------------

func TestParseProviderSource_twoPartSource(t *testing.T) {
	s, err := parseProviderSource("myprovider", "myorg/myprovider", terraformRegistry)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if s.Host != "registry.terraform.io" || s.Namespace != "myorg" || s.Type != "myprovider" {
		t.Fatalf("unexpected source: %#v", s)
	}
}

func TestParseProviderSource_threePartSource(t *testing.T) {
	s, err := parseProviderSource("myprovider", "example.com/myorg/myprovider", terraformRegistry)
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if s.Host != "example.com" || s.Namespace != "myorg" || s.Type != "myprovider" {
		t.Fatalf("unexpected source: %#v", s)
	}
}

func TestParseProviderSource_emptyHost(t *testing.T) {
	_, err := parseProviderSource("myprovider", " /myorg/myprovider", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for empty host segment")
	}
	if !strings.Contains(err.Error(), "host segment must not be empty") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_invalidNamespaceTwoPart(t *testing.T) {
	_, err := parseProviderSource("myprovider", "invalid ns/myprovider", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for invalid namespace in 2-part source")
	}
	if !strings.Contains(err.Error(), "invalid namespace segment") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_invalidTypeTwoPart(t *testing.T) {
	_, err := parseProviderSource("myprovider", "myorg/invalid type", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for invalid type in 2-part source")
	}
	if !strings.Contains(err.Error(), "invalid type segment") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_tooManyParts(t *testing.T) {
	_, err := parseProviderSource("myprovider", "a/b/c/d", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for too many source parts")
	}
	if !strings.Contains(err.Error(), "invalid provider source") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_onePart(t *testing.T) {
	_, err := parseProviderSource("myprovider", "justonepart", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for single-part source")
	}
	if !strings.Contains(err.Error(), "invalid provider source") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_threePartInvalidNamespace(t *testing.T) {
	_, err := parseProviderSource("myprovider", "example.com/invalid ns/myprovider", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for invalid namespace in 3-part source")
	}
	if !strings.Contains(err.Error(), "invalid namespace segment") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestParseProviderSource_threePartInvalidType(t *testing.T) {
	_, err := parseProviderSource("myprovider", "example.com/myorg/invalid type", terraformRegistry)
	if err == nil {
		t.Fatal("expected error for invalid type in 3-part source")
	}
	if !strings.Contains(err.Error(), "invalid type segment") {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// ---------------------------------------------------------------------------
// decodeProviderConfig additional paths via LoadConfig
// ---------------------------------------------------------------------------

func TestLoadConfig_providerExprDiagsError(t *testing.T) {
	// A scope traversal evaluated with nil context produces a diags error
	// inside decodeProviderConfig.
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = some_undefined_variable
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for variable reference in provider value")
	}
}

func TestLoadConfig_providerMissingVersionsKey(t *testing.T) {
	// An object without a "versions" key triggers the !ok branch.
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = {
    source = "myorg/myprovider"
  }
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for missing versions key")
	}
	if !strings.Contains(err.Error(), "versions") {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestLoadConfig_providerVersionsNonStringEntries(t *testing.T) {
	// A tuple of numbers triggers the "versions entries must be strings" branch.
	src := []byte(`
terraform { version = "1.9.0" }
providers {
  myprovider = {
    versions = [1, 2, 3]
  }
}
`)
	_, err := LoadConfig(src, "test.hcl")
	if err == nil {
		t.Fatal("expected error for non-string versions entries")
	}
	if !strings.Contains(err.Error(), "versions entries must be strings") {
		t.Fatalf("unexpected error: %s", err)
	}
}

// ---------------------------------------------------------------------------
// validateProviderToken
// ---------------------------------------------------------------------------

func TestValidateProviderToken_valid(t *testing.T) {
	if err := validateProviderToken("valid-token123", "test"); err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
}

func TestValidateProviderToken_invalid(t *testing.T) {
	if err := validateProviderToken("invalid token!", "test"); err == nil {
		t.Fatal("expected error for invalid token")
	}
}

func TestValidateProviderToken_startsWithUnderscore(t *testing.T) {
	if err := validateProviderToken("_bad", "test"); err == nil {
		t.Fatal("expected error for token starting with underscore")
	}
}

func TestLoadConfigOpenTofu(t *testing.T) {
	cfg, err := LoadConfigFile("examples/opentofu-null.hcl")
	if err != nil {
		t.Fatal(err)
	}
	name, display, release, registry := cfg.core()
	if name != "tofu" || display != "OpenTofu" || release != "1.11.7" || registry != "registry.opentofu.org" {
		t.Fatalf("unexpected OpenTofu core: %s %s %s %s", name, display, release, registry)
	}
	for _, tc := range []struct {
		source string
		want   providerSource
	}{
		{"", providerSource{registry, "hashicorp", "null"}},
		{"someorg/null", providerSource{registry, "someorg", "null"}},
		{"registry.terraform.io/hashicorp/null", providerSource{terraformRegistry, "hashicorp", "null"}},
	} {
		got, err := parseProviderSource("null", tc.source, registry)
		if err != nil || got != tc.want {
			t.Errorf("source %q: got %+v, %v, want %+v", tc.source, got, err, tc.want)
		}
	}
}

func TestLoadConfigRejectsInvalidCore(t *testing.T) {
	for _, src := range []string{
		`opentofu { version = null }`,
		`opentofu { version = "1.5.0" }`,
		`opentofu { version = ">= 1.6.0" }`,
		"opentofu { version = \"1.11.7\" }\nterraform { version = \"1.9.8\" }",
		"opentofu { version = \"\" }\nopentofu { version = \"1.11.7\" }",
	} {
		if _, err := LoadConfig([]byte(src), "test.hcl"); err == nil {
			t.Errorf("expected invalid config to be rejected: %s", src)
		}
	}
}
