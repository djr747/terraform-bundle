package main

import "testing"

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
	s, err := parseProviderSource("aws", "")
	if err != nil {
		t.Fatalf("unexpected error: %s", err)
	}
	if s.Host != "registry.terraform.io" || s.Namespace != "hashicorp" || s.Type != "aws" {
		t.Fatalf("unexpected source: %#v", s)
	}
}
