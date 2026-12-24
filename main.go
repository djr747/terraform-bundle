package main

import (
	"fmt"
	"io"
	"log"
	"os"
)

// bundleVersion is the terraform-bundle release version. Release builds
// inject it from the VERSION manifest via -ldflags "-X
// main.bundleVersion=vX.Y.Z"; local builds report "dev".
var bundleVersion = "dev"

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

	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "-version" || args[0] == "--version") {
		fmt.Fprintf(os.Stdout, "terraform-bundle %s\n", bundleVersion)
		return
	}

	if len(args) < 1 || args[0] != "package" {
		ui.Error("Usage: terraform-bundle [-version] package [options] <config-file>")
		os.Exit(1)
	}

	cmd := &PackageCommand{ui: ui}
	os.Exit(cmd.Run(args[1:]))
}
