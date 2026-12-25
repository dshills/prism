package redact

import "strings"

// anchor is the kind of secret that can start at some place in a text.
type anchor int

const (
	noAnchor   anchor = iota
	plain             // secretPattern decides within a bounded read
	jwt               // a run of token characters, of any length
	connString        // a run of URL characters, of any length
)

// anchorStart marks the bytes a secret can start with, in either case.
var anchorStart = func() (t [256]bool) {
	for _, c := range []byte("aAsStTpPcCbBkKmMrRegx") {
		t[c] = true
	}
	return t
}()

// redactInline replaces every match of secretPattern with the placeholder,
// leftmost first. The pattern's alternatives share no literal prefix, so a
// search with it steps the regexp engine over every byte; nearly all of them
// cannot start a secret, which anchorAt tells from the next few bytes.
func redactInline(text string) string {
	var b strings.Builder
	copied := 0 // text before here is in b
	// Once a JWT or a connection string has failed to match, one starting
	// later in the same run of characters fails too: whatever completes the
	// later one would complete the first. Skipping them keeps a long run of
	// starts ("eyJeyJeyJ...") from being read once for each.
	jwtFailed, connFailed := 0, 0
	for i := 0; i < len(text); {
		if !anchorStart[text[i]] {
			i++
			continue
		}
		kind := anchorAt(text[i:])
		if kind == noAnchor || kind == jwt && i < jwtFailed || kind == connString && i < connFailed {
			i++
			continue
		}
		m := secretPattern.FindStringIndex(text[i:])
		if m == nil {
			switch kind {
			case jwt:
				jwtFailed = runEnd(text, i, isJWTByte)
			case connString:
				connFailed = runEnd(text, i, isURLByte)
			}
			i++
			continue
		}
		b.WriteString(text[copied:i])
		i += writeRedacted(&b, text[i:i+m[1]])
		copied = i
	}
	if copied == 0 {
		return text
	}
	b.WriteString(text[copied:])
	return b.String()
}

// writeRedacted writes the placeholder for secret and returns how much of it
// that covers. A secret can span lines (a quoted value, or one below its
// key); each keeps its line, diff marker and indentation, so the lines after
// it keep their numbers. The secret ends early where a line starts another
// hunk or file, which an unclosed quote can run into.
func writeRedacted(b *strings.Builder, secret string) int {
	b.WriteString(placeholder)
	first, _, more := strings.Cut(secret, "\n")
	n := len(first)
	for more {
		var line string
		line, _, more = strings.Cut(secret[n+1:], "\n")
		if isFileBoundary(line) || strings.HasPrefix(line, "@@ -") {
			return n
		}
		n += 1 + len(line)
		b.WriteByte('\n')
		marker, body := "", line
		if line != "" && strings.IndexByte("+- ", line[0]) >= 0 {
			marker, body = line[:1], line[1:]
		}
		value := strings.TrimLeft(body, " \t")
		b.WriteString(marker)
		b.WriteString(body[:len(body)-len(value)])
		if value != "" && value != "\r" {
			b.WriteString(placeholder)
		} else {
			b.WriteString(value)
		}
	}
	return n
}

// anchorAt is the kind of secret s can start with. It may name one that
// secretPattern then refuses, but never the reverse.
func anchorAt(s string) anchor {
	switch s[0] {
	case 'a', 'A':
		if strings.HasPrefix(s, "AKIA") {
			return plain
		}
		if hasFold(s, "api") {
			rest := skipDash(s[len("api"):])
			return assigned(rest, "key", "secret")
		}
		if hasFold(s, "aws") {
			rest := skipDash(s[len("aws"):])
			if !hasFold(rest, "secret") {
				return noAnchor
			}
			rest = skipDash(rest[len("secret"):])
			if !hasFold(rest, "access") {
				return noAnchor
			}
			return assigned(skipDash(rest[len("access"):]), "key")
		}
		return scheme(s, "amqp")
	case 's', 'S':
		if strings.HasPrefix(s, "sk-") {
			return plain
		}
		return assigned(s, "secret")
	case 't', 'T':
		return assigned(s, "token")
	case 'k', 'K':
		return assigned(s, "key")
	case 'c', 'C':
		return assigned(s, "credential")
	case 'p', 'P':
		if hasFold(s, "pass") {
			return assigned(s, "password", "passwd")
		}
		return scheme(s, "postgres", "postgresql")
	case 'm', 'M':
		return scheme(s, "mongodb", "mysql")
	case 'r', 'R':
		return scheme(s, "redis")
	case 'b', 'B':
		if hasFold(s, "bearer") && len(s) > len("bearer") && isSpace(s[len("bearer")]) {
			return plain
		}
	case 'e':
		if strings.HasPrefix(s, "eyJ") {
			return jwt
		}
	case 'g':
		if len(s) > 3 && s[1] == 'h' && s[3] == '_' {
			return plain
		}
	case 'x':
		if strings.HasPrefix(s, "xox") {
			return plain
		}
	}
	return noAnchor
}

// assigned is plain when s starts with one of the names, in any case, and
// then, after any space, a ':' or '='.
func assigned(s string, names ...string) anchor {
	for _, name := range names {
		if !hasFold(s, name) {
			continue
		}
		i := len(name)
		for i < len(s) && isSpace(s[i]) {
			i++
		}
		if i < len(s) && (s[i] == ':' || s[i] == '=') {
			return plain
		}
	}
	return noAnchor
}

// scheme is connString when s starts with one of the names and "://".
func scheme(s string, names ...string) anchor {
	for _, name := range names {
		if hasFold(s, name) && strings.HasPrefix(s[len(name):], "://") {
			return connString
		}
	}
	return noAnchor
}

func hasFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func skipDash(s string) string {
	if s != "" && (s[0] == '_' || s[0] == '-') {
		return s[1:]
	}
	return s
}

func runEnd(s string, i int, in func(byte) bool) int {
	for i < len(s) && in(s[i]) {
		i++
	}
	return i
}

// isSpace is the regexp class \s.
func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

func isJWTByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

func isURLByte(c byte) bool {
	return !isSpace(c) && c != '"' && c != '\''
}
