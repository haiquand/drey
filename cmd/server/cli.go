package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/haiquand/drey/internal/core/declarative"
)

const cliUsage = "usage: drey-server <serve|fmt|lint|healthcheck>"

func isCLISubcommand(name string) bool {
	return name == "fmt" || name == "lint" || name == "healthcheck"
}

// runFmtCommand implements `drey-server fmt [-w] <file|->`.
func runFmtCommand(args []string, stdin io.Reader, stdout io.Writer) error {
	flags := flag.NewFlagSet("drey-server fmt", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	write := flags.Bool("w", false, "write the formatted result back to the source file")
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("fmt: %w", err)
	}
	if flags.NArg() != 1 {
		return errors.New("usage: drey-server fmt [-w] <file|->")
	}
	target := flags.Arg(0)
	if *write && target == "-" {
		return errors.New("fmt: -w cannot be used with standard input")
	}
	src, mode, err := readCLIInput(target, stdin)
	if err != nil {
		return err
	}
	var formatted []byte
	if target == "-" {
		formatted, err = declarative.FormatYAML(src)
	} else {
		formatted, err = declarative.FormatYAMLFile(target, src)
	}
	if err != nil {
		return err
	}
	if *write {
		if err := os.WriteFile(target, formatted, mode); err != nil {
			return fmt.Errorf("fmt: write %s: %w", target, err)
		}
		return nil
	}
	if _, err := stdout.Write(formatted); err != nil {
		return fmt.Errorf("fmt: write output: %w", err)
	}
	return nil
}

// runLintCommand implements `drey-server lint [file_or_dir...]`. With no
// arguments it scans the current directory (`.`). A single `-` reads and lints
// stdin as Bundle YAML v1 or legacy single-Job YAML.
func runLintCommand(args []string, stdin io.Reader, _ io.Writer) error {
	flags := flag.NewFlagSet("drey-server lint", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("lint: %w", err)
	}
	paths := flags.Args()
	if len(paths) == 0 {
		if err := declarative.LintDir("."); err != nil {
			return fmt.Errorf("lint .: %w", err)
		}
		return nil
	}
	if len(paths) == 1 && paths[0] == "-" {
		src, _, err := readCLIInput("-", stdin)
		if err != nil {
			return err
		}
		if err := declarative.LintYAML(src); err != nil {
			return fmt.Errorf("lint -: %w", err)
		}
		return nil
	}
	if err := declarative.LintPaths(paths); err != nil {
		return err
	}
	return nil
}

func readCLIInput(target string, stdin io.Reader) ([]byte, os.FileMode, error) {
	if target == "-" {
		data, err := io.ReadAll(stdin)
		if err != nil {
			return nil, 0, fmt.Errorf("read standard input: %w", err)
		}
		return data, 0o644, nil
	}
	mode := os.FileMode(0o644)
	if info, err := os.Stat(target); err == nil {
		mode = info.Mode().Perm()
	}
	data, err := os.ReadFile(target)
	if err != nil {
		return nil, 0, err
	}
	return data, mode, nil
}
