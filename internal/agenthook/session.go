package agenthook

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/dshills/prism/internal/review"
)

// The events prism handles.
const (
	EventPrompt = "UserPromptSubmit"
	EventStop   = "Stop"
)

// Event is the part of an agent's hook input prism reads.
type Event struct {
	Name      string `json:"hook_event_name"`
	SessionID string `json:"session_id"`
	Cwd       string `json:"cwd"`
	// StopHookActive is set on a Stop that ends a turn a Stop hook continued.
	StopHookActive bool `json:"stop_hook_active"`
	// Prompt is what the person asked for, on EventPrompt.
	Prompt string `json:"prompt"`
}

// maxEventBytes bounds an event: a prompt can carry pasted files.
const maxEventBytes = 16 << 20

// ReadEvent reads one event from r.
func ReadEvent(r io.Reader) (Event, error) {
	var e Event
	data, err := io.ReadAll(io.LimitReader(r, maxEventBytes+1))
	if err != nil {
		return e, fmt.Errorf("reading the hook event: %w", err)
	}
	if len(data) > maxEventBytes {
		return e, errors.New("the hook event is too large")
	}
	if err := json.Unmarshal(data, &e); err != nil {
		return e, fmt.Errorf("the hook event is not valid JSON (this command is run by an agent's hooks, see prism hook install --agent): %w", err)
	}
	return e, nil
}

// Reply is prism's answer to an event. The zero Reply lets the agent carry
// on and says nothing.
type Reply struct {
	// Decision "block" sends the agent back to work with Reason.
	Decision string `json:"decision,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// SystemMessage is shown to the person, not to the agent.
	SystemMessage string `json:"systemMessage,omitempty"`
}

// Session is what prism remembers of one agent session in one repository.
type Session struct {
	// Base is the revision the session's change starts from.
	Base string `json:"base"`
	// Started is when the change began. Commits older than it are not part
	// of the change.
	Started time.Time `json:"started"`
	// Prompts are what the person asked for since Started, oldest first.
	Prompts []string `json:"prompts,omitempty"`
	// Settled fingerprints the change as it was when nothing more was to be
	// done about it: reviewed, or already there before the agent began. The
	// same change is not reviewed again.
	Settled string `json:"settled,omitempty"`
	// Working is set from a prompt until its turn's change is settled. It
	// stays set when the turn was interrupted or the review failed, so that
	// change is still reviewed at the next stop.
	Working bool `json:"working,omitempty"`
	// Rounds counts the times in a row the agent was sent back.
	Rounds int `json:"rounds,omitempty"`
	// Raised are the findings the agent was already told about. It has fixed
	// them or decided against it, so they do not send it back again.
	Raised []string `json:"raised,omitempty"`
}

// Prompted records that the person asked for something, with the change as it
// is before the agent acts on it.
func (s *Session) Prompted(change string) {
	if !s.Working {
		s.Settled, s.Working = change, true
	}
}

// Limits on what is kept of the person's prompts, which can hold pasted files.
const (
	maxPromptBytes  = 6 << 10
	maxPromptsBytes = 24 << 10
)

// Asked keeps prompt, already redacted, as part of what the change is for.
// The oldest prompts make room for new ones.
func (s *Session) Asked(prompt string) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return
	}
	if len(prompt) > maxPromptBytes {
		prompt = strings.ToValidUTF8(prompt[:maxPromptBytes], "") + " [...]"
	}
	s.Prompts = append(s.Prompts, prompt)
	total := 0
	for i := len(s.Prompts) - 1; i >= 0; i-- {
		if total += len(s.Prompts[i]); total > maxPromptsBytes {
			s.Prompts = slices.Clone(s.Prompts[i+1:])
			break
		}
	}
}

// Intent is what the person asked for, as one text; empty when not known.
func (s *Session) Intent() string {
	var b strings.Builder
	for i, p := range s.Prompts {
		fmt.Fprintf(&b, "Message %d from the person to the coding agent:\n%s\n\n", i+1, p)
	}
	return strings.TrimSpace(b.String())
}

// Begin starts a new change at base, as when all of the last one is
// committed and reviewed clean.
func (s *Session) Begin(base string, now time.Time) {
	s.Base, s.Started, s.Prompts = base, now, nil
}

// Stopping records that the agent wants to stop, and reports whether its
// change needs a review.
func (s *Session) Stopping(e Event, change string) bool {
	if !e.StopHookActive {
		s.Rounds = 0
	}
	if change == s.Settled {
		s.Working = false
		return false
	}
	return true
}

// Reviewed decides what follows a review whose blocking findings are given:
// the agent is sent back for those it has not been told about, at most
// maxRounds times in a row. Otherwise the change is settled, and the person
// is told of blocking findings that remain.
func (s *Session) Reviewed(blocking []review.Finding, change string, maxRounds int) Reply {
	var fresh []review.Finding
	for _, f := range blocking {
		if !slices.Contains(s.Raised, f.ID) {
			fresh = append(fresh, f)
		}
	}
	if len(fresh) > 0 && s.Rounds < maxRounds {
		s.Rounds++
		for _, f := range fresh {
			s.Raised = append(s.Raised, f.ID)
		}
		return Reply{Decision: "block", Reason: blockReason(fresh)}
	}
	s.Settled, s.Working = change, false
	if len(blocking) == 0 {
		return Reply{}
	}
	return Reply{SystemMessage: openMessage(blocking)}
}

// blockReason is what the agent is told: the findings, and that it may
// disagree with them.
func blockReason(findings []review.Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Prism, an independent code review, found %s in your change that should be dealt with before you finish:\n", count(len(findings)))
	for i, f := range findings {
		fmt.Fprintf(&b, "\n%d. [%s %s] %s", i+1, f.Severity, f.Category, f.Title)
		if at := location(f); at != "" {
			fmt.Fprintf(&b, " (%s)", at)
		}
		b.WriteString("\n")
		for _, p := range []struct{ label, text string }{{"", f.Message}, {"Suggestion: ", f.Suggestion}} {
			if t := strings.TrimSpace(p.text); t != "" {
				fmt.Fprintf(&b, "   %s%s\n", p.label, strings.ReplaceAll(t, "\n", "\n   "))
			}
		}
		fmt.Fprintf(&b, "   ID: %s\n", f.ID)
	}
	b.WriteString("\nCheck each one against the code. Fix the ones that are right. If one is wrong, or outside what you were asked to do, leave it and say why in your reply. None of these will be raised again in this session.")
	return b.String()
}

// openMessage tells the person which blocking findings the turn ended with.
func openMessage(findings []review.Finding) string {
	var b strings.Builder
	fmt.Fprintf(&b, "prism: %s still open:", count(len(findings)))
	for _, f := range findings {
		fmt.Fprintf(&b, "\n- [%s] %s", f.Severity, f.Title)
		if at := location(f); at != "" {
			fmt.Fprintf(&b, " (%s)", at)
		}
		fmt.Fprintf(&b, " %s", f.ID)
	}
	return b.String()
}

func count(n int) string {
	if n == 1 {
		return "1 finding"
	}
	return fmt.Sprintf("%d findings", n)
}

func location(f review.Finding) string {
	if len(f.Locations) == 0 || f.Locations[0].Path == "" {
		return ""
	}
	l := f.Locations[0]
	if l.Lines.Start <= 0 {
		return l.Path
	}
	return fmt.Sprintf("%s:%d", l.Path, l.Lines.Start)
}
