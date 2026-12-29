package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/dshills/prism/pkg/prism"
	"github.com/spf13/cobra"
)

// version is the release, kept in one place (pkg/prism.Version) so the CLI
// and the library cannot disagree.
const version = prism.Version

// Exit codes per spec section 6.5
const (
	ExitSuccess      = 0
	ExitFindings     = 1
	ExitUsageError   = 2
	ExitAuthError    = 3
	ExitRuntimeError = 4
	// ExitIncomplete: the review did not cover its whole input (a commit or
	// chunk skipped for an error, or a diff truncated at maxDiffBytes). See
	// specs/SPEC-review-integrity.md FR-3.
	ExitIncomplete = 5
)

var rootCmd = &cobra.Command{
	Use:          "prism",
	Short:        "Local AI code review CLI",
	Long:         "Prism reviews code changes using LLM providers and emits findings with deterministic exit codes.",
	SilenceUsage: true,
}

// Run executes the root command and returns an exit code.
func Run() int {
	exitCode = ExitSuccess
	rootCmd.AddCommand(reviewCmd)
	rootCmd.AddCommand(configCmd)
	rootCmd.AddCommand(modelsCmd)
	rootCmd.AddCommand(cacheCmd)
	rootCmd.AddCommand(baselineCmd)
	rootCmd.AddCommand(findingsCmd)
	rootCmd.AddCommand(hookCmd)
	rootCmd.AddCommand(githubCmd)
	rootCmd.AddCommand(evalCmd)
	rootCmd.AddCommand(versionCmd)

	if err := rootCmd.Execute(); err != nil {
		// Cobra already prints the error
		if errors.Is(err, errNotBlocking) {
			return ExitRuntimeError
		}
		return ExitUsageError
	}

	return exitCode
}

// exitCode is set by command handlers to control the process exit code.
var exitCode = ExitSuccess

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print prism version",
	Run: func(cmd *cobra.Command, args []string) {
		_, _ = fmt.Fprintf(os.Stdout, "prism version %s\n", version)
	},
}
