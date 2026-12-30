package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/hcl/v2/hclparse"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

var minTerraformVersion = version.Must(version.NewVersion("0.13.0"))
var minOpenTofuVersion = version.Must(version.NewVersion("1.6.0"))

const terraformRegistry = "registry.terraform.io"
const openTofuRegistry = "registry.opentofu.org"

var providerTokenPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

type Config struct {
	Terraform CoreConfig
	OpenTofu  *CoreConfig
	Providers map[string]ProviderConfig
}

type CoreConfig struct {
	Version string
}

func (c *Config) core() (name, display, release, registry string) {
	if c.OpenTofu != nil {
		return "tofu", "OpenTofu", c.OpenTofu.Version, openTofuRegistry
	}
	return "terraform", "Terraform", c.Terraform.Version, terraformRegistry
}

type ProviderConfig struct {
	Versions []string
	Source   string
}

func LoadConfig(src []byte, filename string) (*Config, error) {
	parser := hclparse.NewParser()
	file, diags := parser.ParseHCL(src, filename)
	if diags.HasErrors() {
		return nil, errors.New(diags.Error())
	}

	body, ok := file.Body.(*hclsyntax.Body)
	if !ok {
		return nil, fmt.Errorf("unsupported HCL body type")
	}

	cfg := &Config{Providers: make(map[string]ProviderConfig)}
	coreSeen := ""

	for _, block := range body.Blocks {
		switch block.Type {
		case "terraform", "opentofu":
			if coreSeen == block.Type {
				return nil, fmt.Errorf("%s block must appear only once", block.Type)
			}
			if coreSeen != "" {
				return nil, fmt.Errorf("choose either a terraform or an opentofu block")
			}
			coreSeen = block.Type
			core, err := decodeCoreConfig(block)
			if err != nil {
				return nil, err
			}
			if block.Type == "opentofu" {
				cfg.OpenTofu = &core
			} else {
				cfg.Terraform = core
			}
		case "providers":
			if err := cfg.loadProviders(block); err != nil {
				return nil, err
			}
		}
	}

	if err := cfg.validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

func (c *Config) loadProviders(block *hclsyntax.Block) error {
	for name, attr := range block.Body.Attributes {
		provider, err := decodeProviderConfig(attr.Expr)
		if err != nil {
			return fmt.Errorf("providers.%s: %w", name, err)
		}
		c.Providers[name] = provider
	}
	return nil
}

func LoadConfigFile(filename string) (*Config, error) {
	src, err := os.ReadFile(filename)
	if err != nil {
		return nil, err
	}
	return LoadConfig(src, filename)
}

func (c *Config) validate() error {
	_, display, release, registry := c.core()
	block := strings.ToLower(display)
	if release == "" {
		return fmt.Errorf("%s.version is required", block)
	}

	v, err := version.NewVersion(release)
	if err != nil {
		return fmt.Errorf("%s.version: %s", block, err)
	}
	if c.OpenTofu != nil {
		if v.LessThan(minOpenTofuVersion) || v.String() != release {
			return fmt.Errorf("opentofu.version must be an exact version written as published (1.6.0 or later)")
		}
	} else if v.LessThan(minTerraformVersion) {
		return fmt.Errorf("this version of terraform-bundle can only build bundles for Terraform v0.13 and later")
	}

	if c.Providers == nil {
		c.Providers = map[string]ProviderConfig{}
	}

	for name, p := range c.Providers {
		if err := p.validate(name, registry); err != nil {
			return err
		}
	}

	return nil
}

func (p ProviderConfig) validate(name, registry string) error {
	if len(p.Versions) == 0 {
		return fmt.Errorf("provider.%s: required \"versions\" argument not found", name)
	}
	for _, constraint := range p.Versions {
		if _, err := version.NewConstraint(constraint); err != nil {
			return fmt.Errorf("providers.%s: %s", name, err)
		}
	}
	if _, err := parseProviderSource(name, p.Source, registry); err != nil {
		return fmt.Errorf("providers.%s: %s", name, err)
	}
	return nil
}

func decodeCoreConfig(block *hclsyntax.Block) (CoreConfig, error) {
	attr, ok := block.Body.Attributes["version"]
	if !ok {
		return CoreConfig{}, fmt.Errorf("%s.version is required", block.Type)
	}
	release, err := literalString(attr.Expr)
	if err != nil {
		return CoreConfig{}, fmt.Errorf("%s.version: %w", block.Type, err)
	}
	return CoreConfig{Version: release}, nil
}

func decodeProviderConfig(expr hclsyntax.Expression) (ProviderConfig, error) {
	val, diags := expr.Value(nil)
	if diags.HasErrors() {
		return ProviderConfig{}, errors.New(diags.Error())
	}
	if !val.Type().IsObjectType() && !val.Type().IsMapType() {
		return ProviderConfig{}, fmt.Errorf("provider config must be an object")
	}

	cfg := ProviderConfig{}
	attrs := val.AsValueMap()

	versionsVal, ok := attrs["versions"]
	if !ok {
		return ProviderConfig{}, fmt.Errorf("required \"versions\" argument not found")
	}
	if !versionsVal.IsNull() && (versionsVal.Type().IsTupleType() || versionsVal.Type().IsListType()) {
		iter := versionsVal.ElementIterator()
		for iter.Next() {
			_, item := iter.Element()
			if item.IsNull() || item.Type() != cty.String {
				return ProviderConfig{}, fmt.Errorf("versions entries must be strings")
			}
			cfg.Versions = append(cfg.Versions, item.AsString())
		}
	} else {
		return ProviderConfig{}, fmt.Errorf("required \"versions\" argument not found")
	}

	sourceVal, ok := attrs["source"]
	if ok && !sourceVal.IsNull() {
		if sourceVal.Type() != cty.String {
			return ProviderConfig{}, fmt.Errorf("source must be a string")
		}
		cfg.Source = sourceVal.AsString()
	}

	return cfg, nil
}

func literalString(expr hclsyntax.Expression) (string, error) {
	val, diags := expr.Value(nil)
	if diags.HasErrors() {
		return "", errors.New(diags.Error())
	}
	if val.IsNull() || val.Type() != cty.String {
		return "", fmt.Errorf("must be a string")
	}
	return val.AsString(), nil
}

type providerSource struct {
	Host      string
	Namespace string
	Type      string
}

func parseProviderSource(defaultName, source, registry string) (providerSource, error) {
	if source == "" {
		if err := validateProviderToken(defaultName, "type"); err != nil {
			return providerSource{}, err
		}
		return providerSource{Host: registry, Namespace: "hashicorp", Type: defaultName}, nil
	}

	parts := strings.Split(source, "/")
	switch len(parts) {
	case 2:
		if err := validateProviderToken(parts[0], "namespace"); err != nil {
			return providerSource{}, err
		}
		if err := validateProviderToken(parts[1], "type"); err != nil {
			return providerSource{}, err
		}
		return providerSource{Host: registry, Namespace: parts[0], Type: parts[1]}, nil
	case 3:
		if err := validateProviderHost(parts[0]); err != nil {
			return providerSource{}, err
		}
		if err := validateProviderToken(parts[1], "namespace"); err != nil {
			return providerSource{}, err
		}
		if err := validateProviderToken(parts[2], "type"); err != nil {
			return providerSource{}, err
		}
		return providerSource{Host: parts[0], Namespace: parts[1], Type: parts[2]}, nil
	default:
		return providerSource{}, fmt.Errorf("invalid provider source %q: expected namespace/type or host/namespace/type", source)
	}
}

func validateProviderToken(v, segment string) error {
	if !providerTokenPattern.MatchString(v) {
		return fmt.Errorf("invalid %s segment %q", segment, v)
	}
	return nil
}

// validateProviderHost validates the optional host segment of a provider
// source ("host/namespace/type"). The host flows into filesystem paths
// (bundle plugin directories) and request URLs, so traversal segments
// ("..", empty labels) must not pass. Accepted: dot-separated labels
// matching the token pattern, with an optional numeric port suffix
// (e.g. "registry.terraform.io", "localhost", "127.0.0.1:8443").
func validateProviderHost(host string) error {
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("host segment must not be empty")
	}
	hostOnly := host
	if i := strings.LastIndex(host, ":"); i >= 0 {
		port := host[i+1:]
		if port == "" || strings.Trim(port, "0123456789") != "" {
			return fmt.Errorf("invalid host segment %q", host)
		}
		hostOnly = host[:i]
	}
	for _, label := range strings.Split(hostOnly, ".") {
		if !providerTokenPattern.MatchString(label) {
			return fmt.Errorf("invalid host segment %q", host)
		}
	}
	return nil
}
