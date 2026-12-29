package agenthook

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
)

// Command is what identifies prism's own entries in an agent's hook file.
const Command = "prism hook run"

// own matches the commands that run prism's hook: by itself, by its path, or
// behind a check that it is installed. A command that only mentions it, or
// does more, is someone else's.
var own = regexp.MustCompile(`^\s*(?:if command -v prism >/dev/null 2>&1; then )?(?:[\w.~$/-]*/)?prism hook run(?: +[\w.=-]+)*(?:; fi)?\s*$`)

// timeoutSeconds is how long the agent waits for prism at each event.
const timeoutSeconds = 600

type handler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type group struct {
	Hooks []handler `json:"hooks"`
}

// Install returns the hook file data with command run at each event prism
// handles, replacing entries of an earlier install. Everything else in the
// file, its order included, is kept. Claude Code's settings.json and Codex's
// hooks.json share the format; empty data is a new file.
func Install(data []byte, command string) ([]byte, error) {
	return edit(data, func(event string) (json.RawMessage, error) {
		if event != EventPrompt && event != EventStop {
			return nil, nil
		}
		return marshal(group{Hooks: []handler{{Type: "command", Command: command, Timeout: timeoutSeconds}}})
	})
}

// Uninstall returns the hook file data without prism's entries.
func Uninstall(data []byte) ([]byte, error) {
	return edit(data, func(string) (json.RawMessage, error) { return nil, nil })
}

// edit removes prism's entries from every event, then adds the group ours
// gives for it, if any.
func edit(data []byte, ours func(event string) (json.RawMessage, error)) ([]byte, error) {
	var file object
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &file); err != nil {
			return nil, err
		}
	}
	var hooks object
	if raw, ok := file.get("hooks"); ok {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return nil, fmt.Errorf(`"hooks": %w`, err)
		}
	}
	events := []string{EventPrompt, EventStop}
	for _, m := range hooks {
		if m.key != EventPrompt && m.key != EventStop {
			events = append(events, m.key)
		}
	}
	for _, event := range events {
		var groups []json.RawMessage
		raw, had := hooks.get(event)
		if had {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, fmt.Errorf("hooks.%s: %w", event, err)
			}
		}
		kept, removed, err := withoutPrism(groups)
		if err != nil {
			return nil, fmt.Errorf("hooks.%s: %w", event, err)
		}
		add, err := ours(event)
		if err != nil {
			return nil, err
		}
		if add != nil {
			kept = append(kept, add)
		}
		switch {
		case len(kept) == 0 && removed:
			hooks.remove(event)
		case add != nil || removed:
			raw, err := marshal(kept)
			if err != nil {
				return nil, err
			}
			hooks.set(event, raw)
		}
	}
	if len(hooks) == 0 {
		file.remove("hooks")
	} else {
		raw, err := marshal(hooks)
		if err != nil {
			return nil, err
		}
		file.set("hooks", raw)
	}
	raw, err := marshal(file)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := json.Indent(&out, raw, "", "  "); err != nil {
		return nil, err
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// withoutPrism is groups less prism's handlers, and less a group that held
// nothing else.
func withoutPrism(groups []json.RawMessage) (kept []json.RawMessage, removed bool, err error) {
	for _, raw := range groups {
		var g object
		if err := json.Unmarshal(raw, &g); err != nil {
			return nil, false, err
		}
		list, ok := g.get("hooks")
		if !ok {
			kept = append(kept, raw)
			continue
		}
		var handlers []json.RawMessage
		if err := json.Unmarshal(list, &handlers); err != nil {
			return nil, false, err
		}
		var others []json.RawMessage
		for _, h := range handlers {
			var c struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(h, &c) == nil && own.MatchString(c.Command) {
				continue
			}
			others = append(others, h)
		}
		if len(others) == len(handlers) {
			kept = append(kept, raw)
			continue
		}
		removed = true
		if len(others) == 0 {
			continue
		}
		list, err := marshal(others)
		if err != nil {
			return nil, false, err
		}
		g.set("hooks", list)
		if raw, err = marshal(g); err != nil {
			return nil, false, err
		}
		kept = append(kept, raw)
	}
	return kept, removed, nil
}

// object is a JSON object that keeps its members' order, so editing a
// person's settings changes only prism's part of them.
type object []member

type member struct {
	key   string
	value json.RawMessage
}

func (o object) get(key string) (json.RawMessage, bool) {
	for _, m := range o {
		if m.key == key {
			return m.value, true
		}
	}
	return nil, false
}

func (o *object) set(key string, value json.RawMessage) {
	for i := range *o {
		if (*o)[i].key == key {
			(*o)[i].value = value
			return
		}
	}
	*o = append(*o, member{key, value})
}

func (o *object) remove(key string) {
	kept := (*o)[:0:0]
	for _, m := range *o {
		if m.key != key {
			kept = append(kept, m)
		}
	}
	*o = kept
}

func (o *object) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil {
		return err
	} else if tok != json.Delim('{') {
		return fmt.Errorf("want a JSON object, got %.20s", data)
	}
	*o = nil
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return err
		}
		o.set(key, value)
	}
	return nil
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := marshal(m.key)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(m.value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// marshal is json.Marshal without HTML escaping: a command's ">" and "&" are
// to stay readable.
func marshal(v any) (json.RawMessage, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
