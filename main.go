package main

import (
	"fmt"
	"io"
	"log"
	"os"
)

const terraformBundleVersion = "0.15.5-fork1"

type stdioUI struct {
	out io.Writer
	err io.Writer
}

func (u *stdioUI) Info(msg string) {
	fmt.Fprintln(u.out, msg)
}

func (u *stdioUI) Error(msg string) {
	fmt.Fprintln(u.err, msg)
}

func main() {
	if os.Getenv("TF_LOG") == "" {
		log.SetOutput(io.Discard)
	}

	ui := &stdioUI{out: os.Stdout, err: os.Stderr}

	if len(os.Args) < 2 || os.Args[1] != "package" {
		ui.Error("Usage: terraform-bundle package [options] <config-file>")
		os.Exit(1)
	}

	cmd := &PackageCommand{ui: ui}
	os.Exit(cmd.Run(os.Args[2:]))
}
