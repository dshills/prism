package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"

	"github.com/dshills/prism/internal/config"
	"github.com/dshills/prism/internal/gitctx"
	"github.com/dshills/prism/internal/github"
	"github.com/dshills/prism/internal/guideline"
	"github.com/dshills/prism/internal/output"
	"github.com/dshills/prism/internal/providers"
	"github.com/spf13/cobra"
)

var (
	flagGHOwner  string
	flagGHRepo   string
	flagGHDryRun bool
)

var githubCmd = &cobra.Command{
	Use:   "github <pr-number>",
	Short: "Review a GitHub pull request",
	Long:  "Fetch a PR diff from GitHub, run review, and optionally post findings as PR review comments.",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		prNumber, err := strconv.Atoi(args[0])
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: invalid PR number %q\n", args[0])
			exitCode = ExitUsageError
			return nil
		}

		cfg, err := loadReviewConfig()
		if err != nil {
			return err
		}

		owner, repo, err := resolveGitHubRepo()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\nUse --owner and --repo flags to specify manually.\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		// Create GitHub client
		ghClient, err := github.NewClient()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitAuthError
			return nil
		}

		ctx := cmd.Context()
		if ctx == nil {
			ctx = context.Background()
		}

		intent, err := readIntent(cmd.InOrStdin(), intentPR)
		if err != nil {
			return err
		}

		// Fetch PR diff
		fmt.Fprintf(os.Stderr, "Fetching PR #%d from %s/%s...\n", prNumber, owner, repo)
		diff, err := ghClient.GetPRDiff(ctx, owner, repo, prNumber)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		if diff == "" {
			_, _ = fmt.Fprintln(os.Stdout, "PR has no diff — nothing to review.")
			return nil
		}

		// The same path filters, exclusions and size limit as a local diff.
		diffResult := gitctx.FromDiff(diff, "github-pr", fmt.Sprintf("#%d", prNumber), buildDiffOpts(cfg))

		diffResult.Intent = intent
		var pr github.PullRequest
		if flagIntent == intentPR || cfg.ShouldRepoRules() {
			pr, err = ghClient.GetPR(ctx, owner, repo, prNumber)
			if err != nil && flagIntent == intentPR {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCode = ExitRuntimeError
				return nil
			}
		}
		if cfg.ShouldRepoRules() {
			// The base branch's rules, so a pull request cannot loosen the
			// ones it is reviewed by.
			paths := guideline.Candidates(diffResult.Files)
			var text map[string]string
			if err == nil {
				text, err = ghClient.ReadFiles(ctx, owner, repo, pr.Base.SHA, paths)
			}
			if err != nil {
				fmt.Fprintf(os.Stderr, "Warning: reviewing without the repository's guidelines: %v\n", err)
			}
			diffResult.Guidelines = guideline.Select(paths, text)
		}
		if flagIntent == intentPR {
			if diffResult.Intent, err = checkedIntent(pr.Title + "\n\n" + pr.Body); err != nil {
				return err
			}
		}

		if flagNoRedact {
			cfg.Privacy.RedactSecrets = config.Bool(false)
			fmt.Fprintln(os.Stderr, "WARNING: secret redaction is disabled")
		}

		// Run review
		report, err := reviewDiff(ctx, diffResult, cfg)
		if err != nil {
			if providers.IsConfigError(err) {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				exitCode = ExitAuthError
				return nil
			}
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		// Compare with an earlier review (--since), so --only-new posts only
		// what is new.
		full := report
		report, err = withDelta(ctx, report, cfg, diffResult.Files)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		// Write local output
		if err := output.WriteReportWithOptions(report, cfg.Format, flagOut, outputOpts()); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing output: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		// Post review to GitHub (unless dry-run)
		if flagGHDryRun {
			fmt.Fprintf(os.Stderr, "Dry run: %d findings found, not posting to GitHub.\n", len(report.Findings))
		} else if diffResult.Diff == "" {
			fmt.Fprintln(os.Stderr, "Every file is excluded from review, not posting to GitHub.")
		} else {
			// Inline only on lines the diff shows: GitHub refuses a whole
			// review over one comment elsewhere.
			ghReview := github.BuildGitHubReviewForDiff(report.Findings, diff)
			fmt.Fprintf(os.Stderr, "Posting review (%d inline comments)...\n", len(ghReview.Comments))

			if err := ghClient.PostReview(ctx, owner, repo, prNumber, ghReview); err != nil {
				fmt.Fprintf(os.Stderr, "Error posting review: %v\n", err)
				exitCode = ExitRuntimeError
				return nil
			}

			fmt.Fprintf(os.Stderr, "Review posted to PR #%d.\n", prNumber)
		}

		// Fail-on threshold first, then exit 5 for a partial review (a
		// truncated diff or a failed chunk), as review does (FR-3).
		rememberReport(full, cfg)
		exitCode = finishExit(report, cfg.FailOn, flagAllowIncomplete)
		return nil
	},
}

func init() {
	addReviewFlags(githubCmd)
	addIntentFlag(githubCmd, `, or "pr" for the pull request's title and description`)
	githubCmd.PersistentFlags().StringVar(&flagGHOwner, "owner", "", "GitHub repository owner (auto-detected if omitted)")
	githubCmd.PersistentFlags().StringVar(&flagGHRepo, "repo", "", "GitHub repository name (auto-detected if omitted)")
	githubCmd.PersistentFlags().BoolVar(&flagGHDryRun, "dry-run", false, "Run without posting to GitHub")
}
