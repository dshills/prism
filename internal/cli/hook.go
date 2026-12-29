package cli

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/dshills/prism/internal/config"
	"github.com/spf13/cobra"
)

const (
	hookMarkerStart = "# >>> prism pre-commit hook >>>"
	hookMarkerEnd   = "# <<< prism pre-commit hook <<<"
)

var (
	hookFailOn      string
	hookFormat      string
	hookMaxFindings int
)

var hookCmd = &cobra.Command{
	Use:   "hook",
	Short: "Manage the git pre-commit hook and coding agents' hooks",
}

var hookInstallCmd = &cobra.Command{
	Use:   "install",
	Short: "Install prism as a git pre-commit hook, or with --agent in a coding agent",
	Long: `Install prism as a git pre-commit hook, which reviews what is staged.

With --agent claude or --agent codex, install it in that coding agent's hooks
instead: when the agent finishes, prism reviews its change and sends it back
to work for findings at or above --fail-on. --scope says where: project
(.claude/settings.json or .codex/hooks.json, shared through the repository),
local (.claude/settings.local.json, Claude Code only) or user (every
project).`,
	RunE: func(cmd *cobra.Command, args []string) error {
		if hookAgent != "" {
			for _, f := range []string{"format", "max-findings"} {
				if cmd.Flags().Changed(f) {
					return fmt.Errorf("--%s applies to the git hook, not to --agent", f)
				}
			}
			return installAgentHook(cmd.Context(), cmd.OutOrStdout())
		}
		// The hook lets a commit through when prism fails, so a bad setting in
		// it would turn the gate off for good.
		if err := cmp.Or(config.CheckFormat(hookFormat), config.CheckFailOn(hookFailOn)); err != nil {
			return err
		}
		hookPath, err := getHookPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		section := generateHookScript(hookFailOn, hookFormat, hookMaxFindings)

		existing, err := os.ReadFile(hookPath)
		if err != nil && !os.IsNotExist(err) {
			fmt.Fprintf(os.Stderr, "Error reading hook file: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		var content string
		if os.IsNotExist(err) || len(existing) == 0 {
			// No existing hook — create new file
			content = "#!/bin/sh\n" + section
		} else {
			content = replacePrismSection(string(existing), section)
		}

		if err := os.MkdirAll(filepath.Dir(hookPath), 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "Error creating hooks directory: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		if err := writeHook(hookPath, content); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing hook file: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		_, _ = fmt.Fprintf(os.Stdout, "Installed prism pre-commit hook at %s\n", hookPath)
		return nil
	},
}

var hookUninstallCmd = &cobra.Command{
	Use:   "uninstall",
	Short: "Remove prism pre-commit hook, or with --agent prism's hooks in a coding agent",
	RunE: func(cmd *cobra.Command, args []string) error {
		if hookAgent != "" {
			return uninstallAgentHook(cmd.Context(), cmd.OutOrStdout())
		}
		hookPath, err := getHookPath()
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		existing, err := os.ReadFile(hookPath)
		if err != nil {
			if os.IsNotExist(err) {
				_, _ = fmt.Fprintln(os.Stdout, "No pre-commit hook found.")
				return nil
			}
			fmt.Fprintf(os.Stderr, "Error reading hook file: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		content := removePrismSection(string(existing))

		// If only shebang (and whitespace) remains, delete the file entirely
		trimmed := strings.TrimSpace(content)
		if trimmed == "" || trimmed == "#!/bin/sh" || trimmed == "#!/bin/bash" {
			if err := os.Remove(hookPath); err != nil {
				fmt.Fprintf(os.Stderr, "Error removing hook file: %v\n", err)
				exitCode = ExitRuntimeError
				return nil
			}
			_, _ = fmt.Fprintf(os.Stdout, "Removed prism pre-commit hook at %s\n", hookPath)
			return nil
		}

		if err := writeHook(hookPath, content); err != nil {
			fmt.Fprintf(os.Stderr, "Error writing hook file: %v\n", err)
			exitCode = ExitRuntimeError
			return nil
		}

		_, _ = fmt.Fprintf(os.Stdout, "Removed prism section from %s\n", hookPath)
		return nil
	},
}

func getHookPath() (string, error) {
	// --git-path is where git itself looks for the hook: core.hooksPath when
	// it is set, and the main repository's hooks from a linked worktree.
	out, err := exec.Command("git", "rev-parse", "--git-path", "hooks/pre-commit").Output()
	if err != nil {
		return "", fmt.Errorf("not a git repository (git rev-parse --git-path failed)")
	}
	return filepath.FromSlash(strings.TrimSpace(string(out))), nil
}

// writeHook writes a hook git can run: an existing file keeps its mode when
// it is written over, and git ignores a hook that is not executable.
func writeHook(path, content string) error {
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	return os.Chmod(path, info.Mode().Perm()|0o111)
}

func generateHookScript(failOn, format string, maxFindings int) string {
	var b strings.Builder
	b.WriteString(hookMarkerStart + "\n")
	// "||" keeps a hook that runs under "set -e" from ending here, before
	// the exit code is looked at.
	b.WriteString("PRISM_EXIT=0\n")
	fmt.Fprintf(&b, "prism review staged --fail-on %s --format %s --max-findings %d || PRISM_EXIT=$?\n", failOn, format, maxFindings)
	b.WriteString("if [ $PRISM_EXIT -eq 1 ]; then\n")
	b.WriteString("  echo \"prism: findings above threshold, commit blocked\"\n")
	b.WriteString("  exit 1\n")
	b.WriteString("elif [ $PRISM_EXIT -ge 2 ]; then\n")
	b.WriteString("  echo \"prism: warning — review encountered an error (exit $PRISM_EXIT), allowing commit\"\n")
	b.WriteString("fi\n")
	b.WriteString(hookMarkerEnd + "\n")
	return b.String()
}

func replacePrismSection(existing, section string) string {
	startIdx := strings.Index(existing, hookMarkerStart)
	endIdx := strings.Index(existing, hookMarkerEnd)

	if startIdx == -1 || endIdx == -1 {
		// No existing prism section — append
		if !strings.HasSuffix(existing, "\n") {
			existing += "\n"
		}
		return existing + section
	}

	// Replace existing section
	before := existing[:startIdx]
	after := existing[endIdx+len(hookMarkerEnd):]
	// Trim leading newline from after to avoid double newlines
	after = strings.TrimPrefix(after, "\n")
	return before + section + after
}

func removePrismSection(existing string) string {
	startIdx := strings.Index(existing, hookMarkerStart)
	endIdx := strings.Index(existing, hookMarkerEnd)

	if startIdx == -1 || endIdx == -1 {
		return existing
	}

	before := existing[:startIdx]
	after := existing[endIdx+len(hookMarkerEnd):]
	after = strings.TrimPrefix(after, "\n")

	return before + after
}

func init() {
	hookCmd.AddCommand(hookInstallCmd)
	hookCmd.AddCommand(hookUninstallCmd)
	for _, c := range []*cobra.Command{hookInstallCmd, hookUninstallCmd} {
		c.Flags().StringVar(&hookAgent, "agent", "", "Coding agent to use instead of git: claude or codex")
		c.Flags().StringVar(&hookScope, "scope", "project", "With --agent, whose hooks: project, local or user")
	}
	hookInstallCmd.Flags().StringVar(&hookFailOn, "fail-on", "high", "Fail on severity threshold (none, low, medium, high)")
	hookInstallCmd.Flags().StringVar(&hookFormat, "format", "text", "Output format (text, json, markdown, sarif)")
	hookInstallCmd.Flags().IntVar(&hookMaxFindings, "max-findings", 10, "Maximum number of findings")
}
