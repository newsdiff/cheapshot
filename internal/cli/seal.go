package cli

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/newsdiff/cheapshot/internal/step"
	"github.com/spf13/cobra"
)

func NewSealCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "seal DIR",
		Short: "Tie what a step gives a model to its version",
		Long: `Writes a fingerprint of every form, with the version, to DIR/sealed.yaml. It covers the
form's text, the description of the answer, unless retry.times is 0 the retry text and the
names of the checks that can go back with it, and the files that step.yaml names under
sealed_with, those with words that a rule or a record brings before the model.
step.yaml is not touched.
From then on call and test refuse the step when one of them or the version is no longer
the one sealed; rank runs it as a draft, and writes no page of it.

A change under the same version is refused: raise version in step.yaml first. The version
cannot go down.

It also writes the fingerprint of every file that step.yaml names under cases_rest_on, those the
test cases were written against. test says so when one has changed since; look the cases over
then and seal again, under the same version.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			version, err := step.Seal(ctx, args[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "Sealed as version %d.\n", version)
			return nil
		},
	}
}
