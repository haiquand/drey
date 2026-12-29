package main

import (
	"fmt"

	"github.com/haiquand/drey/internal/core/declarative"
	"github.com/spf13/cobra"
)

func newLintCmd(deps appEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "lint [file or dir]",
		Args: cobra.ArbitraryArgs,
	}

	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return runLintCommand(deps, args)
	}

	return cmd
}

func runLintCommand(deps appEnv, args []string) error {
	if len(args) == 0 {
		if err := declarative.LintDir("."); err != nil {
			return fmt.Errorf("lint .: %w", err)
		}
		return nil
	}
	if len(args) == 1 && args[0] == "-" {
		src, _, err := readCLIInput("-", deps.stdin)
		if err != nil {
			return err
		}
		if err := declarative.LintYAML(src); err != nil {
			return fmt.Errorf("lint -: %w", err)
		}
		return nil
	}
	if err := declarative.LintPaths(args); err != nil {
		return err
	}
	return nil
}
