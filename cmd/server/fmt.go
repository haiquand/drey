package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/spf13/cobra"
)

func newFmtCmd(deps appEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "fmt <file>",
		Args: cobra.ExactArgs(1),
	}

	var write bool
	cmd.Flags().BoolVarP(&write, "write", "w", false, "write the formatted result back to the source file")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		target := args[0]
		if write && target == "-" {
			return errors.New("fmt: -w cannot be used with standard input")
		}

		return runFmt(deps, write, target)
	}

	return cmd
}

func runFmt(deps appEnv, write bool, target string) error {
	src, mode, err := readCLIInput(target, deps.stdin)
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
	if write {
		if err := os.WriteFile(target, formatted, mode); err != nil {
			return fmt.Errorf("fmt: write %s: %w", target, err)
		}
		return nil
	}
	if _, err := deps.stdout.Write(formatted); err != nil {
		return fmt.Errorf("fmt: write output: %w", err)
	}
	return nil

}
