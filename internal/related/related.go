// Package related finds the code around a change that its diff does not
// show: the definitions of what the added lines use, and the places that use
// what the change alters. A reviewer who sees only the diff has to guess at
// both.
//
// It works by name, on text, for any language whose declarations it can
// recognise (declare.go). It is not a type checker: a name with many
// definitions is left out rather than guessed at. The same change in the same
// tree always gives the same excerpts, since they are part of a cached
// review's key.
package related

import (
	"cmp"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/dshills/prism/internal/diffutil"
)

// Hit is a line that holds one of the words searched for.
type Hit struct {
	Path string
	Line int
	Text string
}

// Tree is the source tree as it is after the change.
type Tree interface {
	// Grep is the lines that hold one of words as a whole word, in files
	// matching one of globs, in a fixed order.
	Grep(words, globs []string) ([]Hit, error)
	// Read is the text of the files at paths; one that cannot be read is
	// left out.
	Read(paths []string) map[string]string
}

// Excerpt is a piece of related code.
type Excerpt struct {
	Path       string
	Start, End int
	Code       string
	// Why says how it relates to the change.
	Why string
}

const (
	maxUsed        = 40 // names looked up per part, used by added lines
	maxChanged     = 20 // and declared by what changed
	maxDefinitions = 3  // of one name; more is ambiguous
	maxCallers     = 3  // excerpts per changed name
	maxBodyLines   = 30 // of a definition
	callerContext  = 5  // lines either side of a use
	minName        = 3
)

// Find returns the code related to each part of a diff, most relevant first,
// at most limit bytes for each. allow says which paths may be shown.
func Find(tree Tree, parts []string, allow func(path string) bool, limit int) ([][]Excerpt, error) {
	needs := make([]need, len(parts))
	words, globs := []string{}, []string{}
	for i, p := range parts {
		needs[i] = scan(p)
		for _, u := range needs[i].used {
			words = append(words, u.name)
		}
		for _, c := range needs[i].changed {
			words = append(words, c.name)
		}
		globs = append(globs, needs[i].globs...)
	}
	slices.Sort(words)
	slices.Sort(globs)
	words, globs = slices.Compact(words), slices.Compact(globs)
	out := make([][]Excerpt, len(parts))
	if len(words) == 0 {
		return out, nil
	}
	hits, err := tree.Grep(words, globs)
	if err != nil {
		return nil, err
	}

	ix := index{defs: map[string][]Hit{}, uses: map[string][]Hit{}}
	wanted := make(map[string]bool, len(words))
	for _, w := range words {
		wanted[w] = true
	}
	for _, h := range hits {
		if !allow(h.Path) {
			continue
		}
		declared := declares(h.Path, h.Text)
		if wanted[declared] {
			ix.defs[declared] = append(ix.defs[declared], h)
		}
		code := codeOnly(h.Path, h.Text)
		seen := map[string]bool{declared: true}
		for _, w := range identifier.FindAllString(code, -1) {
			if wanted[w] && !seen[w] && !isImport(code) {
				seen[w] = true
				ix.uses[w] = append(ix.uses[w], h)
			}
		}
	}

	files := &reader{tree: tree, lines: map[string][]string{}}
	picks := make([][]pick, len(parts))
	var paths []string
	for i, n := range needs {
		picks[i] = n.choose(ix)
		for _, p := range picks[i] {
			paths = append(paths, p.hit.Path)
		}
	}
	files.load(paths)
	for i := range picks {
		out[i] = excerpts(files, picks[i], needs[i].shown, limit)
	}
	return out, nil
}

// index is the hits by name.
type index struct{ defs, uses map[string][]Hit }

// need is what one part of a diff leaves open.
type need struct {
	used    []use
	changed []change
	shown   map[string]map[int]bool // new-file lines the part shows
	globs   []string
}

// use is a name the added lines use, with the qualifiers it is used with
// ("ledger" in ledger.Post).
type use struct {
	name       string
	qualifiers []string
	dir        string // of the first file that uses it
}

// change is a declaration the diff alters.
type change struct {
	name string
	dir  string
	// signature is set when the declaring line itself changed.
	signature bool
}

// pick is a hit chosen to be shown.
type pick struct {
	hit  Hit
	body bool // show the whole declaration rather than the lines around
	why  string
}

var (
	identifier = regexp.MustCompile(`[A-Za-z_$][\w$]*`)
	// reference is a name that is called, or that is capitalised as types,
	// constants and Go's exported names are, with its qualifier.
	reference = regexp.MustCompile(`(?:([A-Za-z_$][\w$]*)\??\.)?([A-Za-z_$][\w$]*)(\s*(?:<[\w\s,.<>\[\]]*>)?\()?`)
)

// scan reads what a part changes and uses.
func scan(part string) need {
	n := need{shown: map[string]map[int]bool{}}
	declared := map[string]bool{}
	type sectionLines struct {
		path  string
		lines []diffutil.Line
	}
	var sections []sectionLines
	for _, sec := range diffutil.SplitSections(part) {
		p := diffutil.PathFromSection(sec)
		lang := languageOf(p)
		if lang == nil {
			continue
		}
		lines := diffutil.PostImageLines(sec)
		sections = append(sections, sectionLines{p, lines})
		n.globs = append(n.globs, lang.globs...)
		if n.shown[p] == nil {
			n.shown[p] = map[int]bool{}
		}
		for _, l := range lines {
			if !l.Removed {
				n.shown[p][l.NewLine] = true
				declared[declares(p, l.Text)] = true
			}
		}
	}
	for _, s := range sections {
		dir := path.Dir(s.path)
		for i, l := range s.lines {
			if !l.Added && !l.Removed || strings.TrimSpace(l.Text) == "" {
				continue
			}
			if name := enclosing(s.path, s.lines, i); len(name) >= minName {
				n.addChanged(change{name: name, dir: dir, signature: declares(s.path, l.Text) == name})
			}
			if !l.Added {
				continue
			}
			code := codeOnly(s.path, l.Text)
			if isImport(code) {
				continue
			}
			for _, m := range reference.FindAllStringSubmatch(code, -1) {
				qualifier, name, call := m[1], m[2], m[3] != ""
				if len(name) < minName || declared[name] || keywords[name] || !call && !isUpper(name[0]) {
					continue
				}
				n.addUsed(name, qualifier, dir)
			}
		}
	}
	return n
}

func (n *need) addChanged(c change) {
	i := slices.IndexFunc(n.changed, func(o change) bool { return o.name == c.name && o.dir == c.dir })
	switch {
	case i >= 0:
		n.changed[i].signature = n.changed[i].signature || c.signature
	case len(n.changed) < maxChanged:
		n.changed = append(n.changed, c)
	}
}

func (n *need) addUsed(name, qualifier, dir string) {
	i := slices.IndexFunc(n.used, func(u use) bool { return u.name == name })
	if i < 0 {
		if len(n.used) == maxUsed {
			return
		}
		i = len(n.used)
		n.used = append(n.used, use{name: name, dir: dir})
	}
	if qualifier != "" && !slices.Contains(n.used[i].qualifiers, qualifier) {
		n.used[i].qualifiers = append(n.used[i].qualifiers, qualifier)
	}
}

// choose picks the hits to show, most relevant first: the users of a
// declaration whose signature changed, what the added lines rely on, then the
// users of declarations whose body changed.
func (n need) choose(ix index) []pick {
	var signature, bodies, defs []pick
	for _, c := range n.changed {
		users := n.unseen(ix.uses[c.name])
		if len(ix.defs[c.name]) > maxDefinitions {
			// A common name: only uses beside it are likely to mean it.
			users = slices.DeleteFunc(users, func(h Hit) bool { return path.Dir(h.Path) != c.dir })
		}
		slices.SortStableFunc(users, func(a, b Hit) int {
			return cmp.Or(
				cmp.Compare(b2i(isTest(a.Path)), b2i(isTest(b.Path))),
				cmp.Compare(b2i(path.Dir(a.Path) != c.dir), b2i(path.Dir(b.Path) != c.dir)))
		})
		why := "uses " + c.name
		if len(users) > maxCallers {
			why += fmt.Sprintf(" (one of %d places)", len(users))
		}
		for _, h := range spread(users, maxCallers) {
			p := pick{hit: h, why: why}
			if c.signature {
				signature = append(signature, p)
			} else {
				bodies = append(bodies, p)
			}
		}
	}
	for _, u := range n.used {
		found := slices.Clone(ix.defs[u.name])
		if len(found) > 1 {
			near := slices.DeleteFunc(slices.Clone(found), func(h Hit) bool { return !u.near(h.Path) })
			if len(near) > 0 {
				found = near
			}
		}
		if len(found) > maxDefinitions {
			continue
		}
		for _, h := range n.unseen(found) {
			defs = append(defs, pick{hit: h, body: true, why: "defines " + u.name})
		}
	}
	return slices.Concat(signature, defs, bodies)
}

// near reports whether a definition at p is likely the one meant: in the
// package or module the name is qualified with, or beside the code using it.
func (u use) near(p string) bool {
	dir := path.Dir(p)
	stem := strings.TrimSuffix(path.Base(p), path.Ext(p))
	return dir == u.dir || slices.Contains(u.qualifiers, path.Base(dir)) || slices.Contains(u.qualifiers, stem)
}

// unseen is hits less the lines the part shows itself.
func (n need) unseen(hits []Hit) []Hit {
	return slices.DeleteFunc(slices.Clone(hits), func(h Hit) bool { return n.shown[h.Path][h.Line] })
}

// spread takes up to max hits, from different files first.
func spread(hits []Hit, max int) []Hit {
	var first, rest []Hit
	files := map[string]bool{}
	for _, h := range hits {
		if files[h.Path] {
			rest = append(rest, h)
			continue
		}
		files[h.Path] = true
		first = append(first, h)
	}
	all := append(first, rest...)
	return all[:min(len(all), max)]
}

// reader reads files once each.
type reader struct {
	tree  Tree
	lines map[string][]string
}

func (r *reader) load(paths []string) {
	slices.Sort(paths)
	for p, text := range r.tree.Read(slices.Compact(paths)) {
		r.lines[p] = strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
}

// excerpts cuts the picks out of their files, up to limit bytes. Code that
// the part shows, or that an earlier excerpt holds, is not repeated.
func excerpts(files *reader, picks []pick, shown map[string]map[int]bool, limit int) []Excerpt {
	var out []Excerpt
	used := 0
	for _, p := range picks {
		lines := files.lines[p.hit.Path]
		at := p.hit.Line - 1
		if at < 0 || at >= len(lines) || slices.ContainsFunc(out, func(e Excerpt) bool {
			return e.Path == p.hit.Path && e.Start <= p.hit.Line && p.hit.Line <= e.End
		}) {
			continue
		}
		var from, to int // lines[from:to]
		if p.body {
			from, to = declaration(lines, at)
		} else {
			from, to = max(0, at-callerContext), min(len(lines), at+callerContext+1)
		}
		for from < at && shown[p.hit.Path][from+1] {
			from++
		}
		for to > at+1 && shown[p.hit.Path][to] {
			to--
		}
		e := Excerpt{Path: p.hit.Path, Start: from + 1, End: to, Code: strings.Join(lines[from:to], "\n"), Why: p.why}
		size := len(e.Code) + len(e.Path) + len(e.Why)
		if used+size > limit {
			continue // a shorter one may still fit
		}
		used += size
		out = append(out, e)
	}
	return out
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isUpper(c byte) bool { return 'A' <= c && c <= 'Z' }
