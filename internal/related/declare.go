package related

import (
	"path"
	"regexp"
	"strings"

	"github.com/dshills/prism/internal/diffutil"
)

// language is how to read one family of file types.
type language struct {
	globs []string
	// declare are patterns of a line that declares something, whose first
	// group is its name.
	declare []*regexp.Regexp
	comment string // starts a line comment
}

func res(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		out[i] = regexp.MustCompile(p)
	}
	return out
}

const modifiers = `(?:(?:pub(?:\([^)]*\))?|public|private|protected|internal|static|final|abstract|override|async|export|open|sealed|partial|unsafe|virtual|suspend|data|const)\s+)`

var (
	golang = &language{
		globs:   []string{"*.go"},
		comment: "//",
		declare: res(
			`^func\s+(?:\([^)]*\)\s*)?(\w+)`,
			`^(?:type|var|const)\s+(\w+)`,
			`^\t([A-Z]\w*)(?:\s+[\w.\[\]*]+)?\s*=[^=]`,              // in a const or var block
			"^\\t([A-Z]\\w*)\\s+[\\w.\\[\\]*{}]+\\s*(?:`.*|//.*)?$", // a struct's field
			`^\t([A-Z]\w*)\(.*\)\s*[\w(*\[].*$`,                     // an interface's method
		),
	}
	python = &language{
		globs:   []string{"*.py", "*.pyi"},
		comment: "#",
		declare: res(
			`^\s*(?:async\s+)?(?:def|class)\s+(\w+)`,
			`^([A-Z_][A-Z0-9_]*)\s*(?::[^=]+)?=[^=]`,
		),
	}
	script = &language{
		globs:   []string{"*.ts", "*.tsx", "*.mts", "*.cts", "*.js", "*.jsx", "*.mjs", "*.cjs"},
		comment: "//",
		declare: res(
			`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(?:async\s+)?(?:function\*?|class|interface|type|enum)\s+([\w$]+)`,
			`^(?:export\s+)?(?:const|let|var)\s+([\w$]+)`,
			`^\s+(?:(?:public|private|protected|static|async|readonly|override|get|set)\s+)*([\w$]+)\s*(?:<[^>]*>)?\([^)]*\)\s*(?::\s*[^{]+)?\{\s*$`,
		),
	}
	// braces are the other languages with C's comments. They share one
	// grammar, since a name is searched for in all of a family's files.
	braces = &language{
		globs:   []string{"*.java", "*.kt", "*.kts", "*.cs", "*.rs", "*.swift", "*.scala", "*.php", "*.c", "*.h", "*.cc", "*.cpp", "*.cxx", "*.hpp", "*.hh"},
		comment: "//",
		declare: res(
			`^\s*`+modifiers+`*(?:fn|func|fun|function|def|class|struct|enum|trait|interface|type|record|object)\s+(\w+)`,
			`^\s*`+modifiers+`+[\w<>\[\],.?*&]+\s+(\w+)\s*\(`,
			`^[A-Za-z_][\w\s*&:<>]*[\s*&](\w+)\s*\([^;]*$`,
		),
	}
	ruby = &language{
		globs:   []string{"*.rb"},
		comment: "#",
		declare: res(`^\s*(?:def|class|module)\s+(?:self\.)?(\w+)`),
	}
)

var languages = func() map[string]*language {
	out := map[string]*language{}
	for _, l := range []*language{golang, python, script, braces, ruby} {
		for _, g := range l.globs {
			out[strings.TrimPrefix(g, "*")] = l
		}
	}
	return out
}()

// languageOf is how to read the file at p; nil when prism does not know.
func languageOf(p string) *language { return languages[strings.ToLower(path.Ext(p))] }

// keywords can stand before a parenthesis without being called, or are too
// common to mean one thing.
var keywords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`if for while switch catch return function func def class new else elif
		and not try with assert await async yield typeof instanceof sizeof foreach match when print super self this
		None True False NULL String Number Boolean Object Array Promise Error Map Set Date`) {
		out[w] = true
	}
	return out
}()

// declares is the name that line, of the file at p, declares; "" for none.
func declares(p, line string) string {
	lang := languageOf(p)
	if lang == nil {
		return ""
	}
	for _, re := range lang.declare {
		if m := re.FindStringSubmatch(line); m != nil && !keywords[m[1]] {
			return m[1]
		}
	}
	return ""
}

// enclosing is the declaration that lines[i] is part of: the nearest line at
// or above it in its hunk that declares something and is indented less, or
// else the one git names in the hunk's header.
func enclosing(p string, lines []diffutil.Line, i int) string {
	if name := declares(p, lines[i].Text); name != "" {
		return name
	}
	depth := indent(lines[i].Text)
	for j := i - 1; j >= 0 && lines[j].Hunk == lines[i].Hunk; j-- {
		if strings.TrimSpace(lines[j].Text) == "" || indent(lines[j].Text) >= depth {
			continue
		}
		if name := declares(p, lines[j].Text); name != "" {
			return name
		}
		depth = indent(lines[j].Text)
	}
	if depth == 0 {
		return ""
	}
	return declares(p, lines[i].Heading)
}

func indent(line string) int { return len(line) - len(strings.TrimLeft(line, " \t")) }

var (
	stringLiteral = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
	rawString     = regexp.MustCompile("`[^`]*`")
)

// codeOnly is line without its strings and comment, near enough: a name in
// either is not a use of it.
func codeOnly(p, line string) string {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "*") || strings.HasPrefix(trimmed, "/*") {
		return ""
	}
	if strings.HasSuffix(p, ".go") {
		line = rawString.ReplaceAllString(line, `""`)
	}
	line = stringLiteral.ReplaceAllString(line, `""`)
	if lang := languageOf(p); lang != nil {
		line, _, _ = strings.Cut(line, lang.comment)
	}
	return line
}

var importLine = regexp.MustCompile(`^\s*(?:import|from|use|using|package|require|#include|export\s*(?:\*|\{[^}]*\})\s*from)\b`)

func isImport(line string) bool { return importLine.MatchString(line) }

var testFile = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|__tests__|spec)/|(?:_test|\.test|\.spec|Tests?)\.\w+$|(?:^|/)test_[^/]*$`)

func isTest(p string) bool { return testFile.MatchString(p) }

// declaration is the lines[from:to] to show for what lines[at] declares: all
// of it, or for a member of one line, such as a field, what it is a member of.
func declaration(lines []string, at int) (from, to int) {
	from, to = block(lines, at)
	depth := indent(lines[at])
	if to > at+1 || depth == 0 {
		return from, to
	}
	for i := at - 1; i >= 0; i-- {
		if strings.TrimSpace(lines[i]) != "" && indent(lines[i]) < depth {
			if a, b := block(lines, i); b > at {
				return a, b
			}
			break // too long to show whole
		}
	}
	return max(0, at-callerContext), min(len(lines), at+callerContext+1)
}

// block is the lines[from:to] of the declaration at lines[at], with the
// comment above it, cut at maxBodyLines.
func block(lines []string, at int) (from, to int) {
	from = at
	for from > 0 && at-from < 8 {
		above := strings.TrimSpace(lines[from-1])
		if !strings.HasPrefix(above, "//") && !strings.HasPrefix(above, "#") && !strings.HasPrefix(above, "*") &&
			!strings.HasPrefix(above, "/*") && !strings.HasPrefix(above, "@") {
			break
		}
		from--
	}
	depth := indent(lines[at])
	to = at + 1
	for i := at + 1; i < len(lines) && i < at+maxBodyLines; i++ {
		text := strings.TrimSpace(lines[i])
		if text == "" {
			continue
		}
		if indent(lines[i]) <= depth {
			// A closing line belongs to it, and one that also opens a block
			// (") error {") goes on.
			if !strings.ContainsRune("})]", rune(text[0])) && text != "{" {
				break
			}
			to = i + 1
			if last := text[len(text)-1]; last != '{' && last != ':' {
				break
			}
			continue
		}
		to = i + 1
	}
	return from, to
}
