package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/dshills/prism/internal/gitctx"
	"github.com/spf13/cobra"
)

// flagIntent says where what was asked for is to be read.
var flagIntent string

const (
	intentStdin   = "-"
	intentCommits = "commits" // the messages of the commits reviewed
	intentPR      = "pr"      // the pull request's title and description

	// maxIntentBytes bounds the request sent with a change.
	maxIntentBytes = 64 << 10
)

func addIntentFlag(cmd *cobra.Command, others string) {
	cmd.Flags().StringVar(&flagIntent, "intent", "",
		"Also check the change against what was asked for: a file (spec, plan, issue), \"-\" for stdin"+others)
}

// readIntent is the text of a file or stdin that --intent names. It is empty
// without the flag, and for the keywords, whose text comes with the change.
func readIntent(stdin io.Reader, keyword string) (string, error) {
	var data []byte
	var err error
	switch flagIntent {
	case "":
		return "", nil
	case keyword:
		return "", nil
	case intentCommits, intentPR:
		return "", fmt.Errorf("--intent %s does not apply here (for a file of that name, use ./%s)", flagIntent, flagIntent)
	case intentStdin:
		data, err = io.ReadAll(io.LimitReader(stdin, maxIntentBytes+1))
	default:
		var f *os.File
		if f, err = os.Open(flagIntent); err == nil {
			data, err = io.ReadAll(io.LimitReader(f, maxIntentBytes+1))
			_ = f.Close()
		}
	}
	if err != nil {
		return "", fmt.Errorf("--intent: %w", err)
	}
	return checkedIntent(string(data))
}

func checkedIntent(text string) (string, error) {
	if len(text) > maxIntentBytes {
		return "", fmt.Errorf("--intent: over %d KB: pass only the part this change is for", maxIntentBytes>>10)
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("--intent: it is empty")
	}
	return text, nil
}

// intentFor is what was asked for according to --intent, for a review of rev
// in mode.
func intentFor(cmd *cobra.Command, mode, rev string) (string, error) {
	if flagIntent != intentCommits || (mode != "commit" && mode != "range") {
		return readIntent(cmd.InOrStdin(), "")
	}
	text, err := gitctx.CommitMessages(cmd.Context(), mode, rev)
	if err != nil {
		return "", fmt.Errorf("--intent commits: %w", err)
	}
	return checkedIntent(text)
}
