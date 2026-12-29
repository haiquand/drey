package main

import (
	"fmt"

	"github.com/haiquand/drey/internal/version"
	"github.com/spf13/cobra"
)

func NewRootCmd(deps appEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:           deps.name,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
	}

	cmd.SetIn(deps.stdin)
	cmd.SetOut(deps.stdout)
	cmd.SetErr(deps.stderr)

	var showVersion bool
	cmd.Flags().BoolVarP(&showVersion, "version", "v", false, "Show drey version")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if showVersion {
			return printVersion(deps)
		}
		return cmd.Help()
	}

	cmd.AddCommand(
		newServerCmd(deps),
		newFmtCmd(deps),
		newLintCmd(deps),
		newHealthcheckCmd(deps),
		newVersionCmd(deps),
	)

	return cmd
}

func bindServerCmd(cmd *cobra.Command, deps appEnv) {

}

func newServerCmd(deps appEnv) *cobra.Command {
	cmd := &cobra.Command{
		Use:  "server",
		Args: cobra.NoArgs,
	}

	registerServerFlags(cmd.Flags())
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {

		cfg, err := loadConfigWithFlags(cmd.Flags(), deps.getenv)
		if err != nil {
			return err
		}

		return runServer(cmd.Context(), cfg, deps)
	}

	return cmd
}

func newVersionCmd(deps appEnv) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print build version",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, args []string) error { return printVersion(deps) },
	}
}

func printVersion(deps appEnv) error {
	_, err := fmt.Fprintln(deps.stdout, version.Info(deps.name))
	return err
}
