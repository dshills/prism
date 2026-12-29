// Package agenthook connects prism to a coding agent's hooks, so a change is
// reviewed when the agent says it is finished (`prism hook run`). Claude Code
// and Codex share the protocol: a hook reads one JSON event on stdin, and may
// answer a Stop event with a reason to keep working.
//
// Session holds what prism remembers of one agent session: where its change
// starts, what was already settled, and which findings the agent was already
// told about. Its methods make the decisions; reading git and calling a model
// is the caller's.
package agenthook
