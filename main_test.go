package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestStdioUI_Info(t *testing.T) {
	var out, errBuf bytes.Buffer
	ui := &stdioUI{out: &out, err: &errBuf}
	ui.Info("hello info")
	if !strings.Contains(out.String(), "hello info") {
		t.Fatalf("expected 'hello info' in stdout, got: %q", out.String())
	}
	if errBuf.Len() != 0 {
		t.Fatalf("unexpected stderr output: %q", errBuf.String())
	}
}

func TestStdioUI_Error(t *testing.T) {
	var out, errBuf bytes.Buffer
	ui := &stdioUI{out: &out, err: &errBuf}
	ui.Error("hello error")
	if !strings.Contains(errBuf.String(), "hello error") {
		t.Fatalf("expected 'hello error' in stderr, got: %q", errBuf.String())
	}
	if out.Len() != 0 {
		t.Fatalf("unexpected stdout output: %q", out.String())
	}
}
