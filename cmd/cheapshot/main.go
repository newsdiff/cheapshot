package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/newsdiff/cheapshot/internal/cli"
	"github.com/newsdiff/cheapshot/internal/runner"
	"github.com/spf13/cobra"

	_ "modernc.org/sqlite"
)

var version = "dev"

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitStatus(err))
	}
}

// exitUnserved is EX_UNAVAILABLE of sysexits.h.
const exitUnserved = 69

func exitStatus(err error) int {
	if errors.Is(err, runner.ErrUnserved) {
		return exitUnserved
	}
	return 1
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "cheapshot",
		Short:   "CLI for LLM batch APIs",
		Long:    "CLI for the OpenAI and Anthropic batch APIs.\nhttps://github.com/newsdiff/cheapshot",
		Version: version,
		// main prints the error; cobra would print it a second time, with the usage text after it.
		SilenceErrors: true,
		SilenceUsage:  true,
	}

	root.AddCommand(
		cli.NewPrepareCmd(),
		cli.NewSubmitCmd(),
		cli.NewStatusCmd(),
		cli.NewResultsCmd(),
		cli.NewRunCmd(),
		cli.NewCallCmd(),
		cli.NewRankCmd(),
		cli.NewScoreCmd(),
		cli.NewSealCmd(),
		cli.NewTestCmd(),
		cli.NewListCmd(),
		cli.NewCancelCmd(),
		cli.NewRecoverCmd(),
		cli.NewExtractCmd(),
	)

	return root
}
