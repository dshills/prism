package agenthook

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dshills/prism/internal/review"
)

func finding(id string) review.Finding {
	return review.Finding{ID: id, Severity: review.SeverityHigh, Category: "bug", Title: "title " + id, Message: "message " + id}
}

func TestSession_RaisesEachFindingOnce(t *testing.T) {
	a, b := finding("a"), finding("b")
	s := Session{}
	s.Prompted("before")
	if s.Stopping(Event{}, "before") {
		t.Fatal("a turn that changed nothing needs no review")
	}
	s.Prompted("before")
	if !s.Stopping(Event{}, "one") {
		t.Fatal("a change needs a review")
	}
	r := s.Reviewed([]review.Finding{a}, "one", 3)
	if r.Decision != "block" || !strings.Contains(r.Reason, "message a") {
		t.Fatalf("new finding: %+v", r)
	}
	if !s.Stopping(Event{StopHookActive: true}, "two") {
		t.Fatal("the fix needs a review")
	}
	r = s.Reviewed([]review.Finding{a, b}, "two", 3)
	if r.Decision != "block" || strings.Contains(r.Reason, "message a") || !strings.Contains(r.Reason, "message b") {
		t.Fatalf("only b is new: %+v", r)
	}
	s.Stopping(Event{StopHookActive: true}, "two")
	r = s.Reviewed([]review.Finding{a, b}, "two", 3)
	if r.Decision != "" || !strings.Contains(r.SystemMessage, "2 findings still open") {
		t.Fatalf("both were raised, so the agent may stop: %+v", r)
	}
	if s.Stopping(Event{}, "two") {
		t.Fatal("a settled change is not reviewed again")
	}
}

func TestSession_RoundLimit(t *testing.T) {
	s := Session{}
	s.Stopping(Event{}, "1")
	if r := s.Reviewed([]review.Finding{finding("a")}, "1", 1); r.Decision != "block" {
		t.Fatalf("round 1: %+v", r)
	}
	s.Stopping(Event{StopHookActive: true}, "2")
	if r := s.Reviewed([]review.Finding{finding("b")}, "2", 1); r.Decision != "" || r.SystemMessage == "" {
		t.Fatalf("past the limit the agent stops and the person is told: %+v", r)
	}
	s.Prompted("2")
	s.Stopping(Event{}, "3")
	if r := s.Reviewed([]review.Finding{finding("c")}, "3", 1); r.Decision != "block" {
		t.Fatalf("a new turn starts counting again: %+v", r)
	}
}

// A turn that was interrupted leaves a change behind; the next prompt must not
// take it as settled.
func TestSession_InterruptedTurnIsStillReviewed(t *testing.T) {
	s := Session{}
	s.Prompted("before")
	s.Prompted("half done")
	if !s.Stopping(Event{}, "half done") {
		t.Fatal("the interrupted turn's change was never reviewed")
	}
}

func TestInstall_KeepsEverythingElse(t *testing.T) {
	const had = `{
  "zeta": 1,
  "hooks": {
    "PostToolUse": [
      {
        "matcher": "Write|Edit",
        "hooks": [
          {
            "type": "command",
            "command": "atlas index > /dev/null && true"
          }
        ]
      }
    ],
    "Stop": [
      {
        "hooks": [
          {
            "type": "command",
            "command": "say done"
          }
        ]
      }
    ]
  },
  "alpha": {
    "b": 1,
    "a": 2
  }
}
`
	once, err := Install([]byte(had), "prism hook run --fail-on high")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Hooks map[string][]group `json:"hooks"`
	}
	if err := json.Unmarshal(once, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Hooks[EventStop]) != 2 || len(got.Hooks[EventPrompt]) != 1 {
		t.Fatalf("installed: %s", once)
	}
	again, err := Install(once, "prism hook run --fail-on medium")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(again), Command); n != 2 || strings.Contains(string(again), "high") {
		t.Fatalf("a second install replaces the first: %s", again)
	}
	back, err := Uninstall(again)
	if err != nil {
		t.Fatal(err)
	}
	if string(back) != had {
		t.Errorf("uninstall left:\n%s\nwant:\n%s", back, had)
	}
}

func TestInstall_NewAndBrokenFiles(t *testing.T) {
	out, err := Install(nil, Command)
	if err != nil || !json.Valid(out) {
		t.Fatalf("new file: %v %s", err, out)
	}
	if out, err = Uninstall(out); err != nil || string(out) != "{}\n" {
		t.Errorf("uninstall: %v %q", err, out)
	}
	for _, bad := range []string{"{", "[]", `{"hooks":[]}`, `{"hooks":{"Stop":{}}}`, "// c\n{}"} {
		if _, err := Install([]byte(bad), Command); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}

func TestSession_Intent(t *testing.T) {
	s := Session{}
	if s.Intent() != "" {
		t.Error("nothing was asked yet")
	}
	s.Asked("first")
	s.Asked("  ")
	s.Asked(strings.Repeat("é", maxPromptBytes))
	if got := s.Intent(); !strings.Contains(got, "first") || !strings.Contains(got, "[...]") || len(s.Prompts) != 2 {
		t.Errorf("%d prompts, intent %.200s", len(s.Prompts), got)
	}
	for range 10 {
		s.Asked(strings.Repeat("x", maxPromptBytes))
	}
	s.Asked("last")
	if got := s.Intent(); strings.Contains(got, "first") || !strings.Contains(got, "last") || len(got) > maxPromptsBytes+1000 {
		t.Errorf("%d bytes kept", len(got))
	}
}

// Only commands that run prism's hook are prism's to replace.
func TestOwn(t *testing.T) {
	for cmd, want := range map[string]bool{
		"prism hook run":                         true,
		"/opt/bin/prism hook run --fail-on high": true,
		"if command -v prism >/dev/null 2>&1; then prism hook run --fail-on medium; fi": true,
		"notify 'prism hook run finished'":                                              false,
		"wrapper prism hook run":                                                        false,
		"myprism hook run":                                                              false,
		"prism hook run --fail-on high; notify":                                         false,
		"prism hook run $(notify)":                                                      false,
		"prism hook run `notify`":                                                       false,
		"prism hook run\nnotify":                                                        false,
		"$HOME/go/bin/prism hook run --no-intent":                                       true,
		"prism hook run && notify":                                                      false,
		"echo a; prism hook run":                                                        false,
	} {
		if got := own.MatchString(cmd); got != want {
			t.Errorf("%q: %v", cmd, got)
		}
	}
}
