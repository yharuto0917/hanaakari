package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/yharuto0917/hanaakari"
)

var version = "dev"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", hanaakari.Name, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet(hanaakari.Name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	showVersion := fs.Bool("version", false, "print version information")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return writeUsage(stdout, fs)
		}
		return fmt.Errorf("parse flags: %w", err)
	}

	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	if *showVersion {
		if _, err := fmt.Fprintf(stdout, "%s %s\n", hanaakari.Name, version); err != nil {
			return fmt.Errorf("write version: %w", err)
		}
		return nil
	}

	return writeUsage(stderr, fs)
}

func writeUsage(w io.Writer, fs *flag.FlagSet) error {
	if _, err := fmt.Fprintf(w, "Usage of %s:\n", hanaakari.Name); err != nil {
		return fmt.Errorf("write usage header: %w", err)
	}
	fs.SetOutput(w)
	fs.PrintDefaults()
	return nil
}
