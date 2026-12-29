package related

import (
	"regexp"
	"strings"
	"testing"
)

// files is a Tree held in memory.
type files map[string]string

func (f files) Grep(words, globs []string) ([]Hit, error) {
	re := regexp.MustCompile(`\b(?:` + strings.Join(words, "|") + `)\b`)
	var out []Hit
	for _, p := range sortedKeys(f) {
		for i, l := range strings.Split(f[p], "\n") {
			if re.MatchString(l) {
				out = append(out, Hit{p, i + 1, l})
			}
		}
	}
	return out, nil
}

func (f files) Read(paths []string) map[string]string { return f }

func sortedKeys(f files) []string {
	var out []string
	for p := range f {
		i := 0
		for i < len(out) && out[i] < p {
			i++
		}
		out = append(out[:i], append([]string{p}, out[i:]...)...)
	}
	return out
}

func diffOf(path, hunk string) string {
	return "diff --git a/" + path + " b/" + path + "\n--- a/" + path + "\n+++ b/" + path + "\n" + hunk
}

func find(t *testing.T, tree files, limit int, parts ...string) [][]Excerpt {
	t.Helper()
	got, err := Find(tree, parts, func(p string) bool { return !strings.HasPrefix(p, "secret/") }, limit)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func why(list []Excerpt) string {
	var out []string
	for _, e := range list {
		out = append(out, e.Path+": "+e.Why)
	}
	return strings.Join(out, "\n")
}

func TestDeclares(t *testing.T) {
	for _, tc := range []struct{ path, line, want string }{
		{"a.go", "func (s *Svc) Post(ctx context.Context) error {", "Post"},
		{"a.go", "type Order struct {", "Order"},
		{"a.go", "\tTotal    int64 // cents", "Total"},
		{"a.go", "\tMaxSize = 10", "MaxSize"},
		{"a.go", "\tGet(id string) (*Order, error)", "Get"},
		{"a.go", "\tGet(id)", ""},
		{"a.go", "\ttotal := 1", ""},
		{"a.go", "\tif Ready(x) {", ""},
		{"a.py", "    async def fetch(self):", "fetch"},
		{"a.py", "MAX_AGE: int = 3", "MAX_AGE"},
		{"a.py", "x = 3", ""},
		{"a.ts", "export async function load(id: string) {", "load"},
		{"a.ts", "export const limit = 3;", "limit"},
		{"a.ts", "  private async send(m: Msg): Promise<void> {", "send"},
		{"a.ts", "  if (ready) {", ""},
		{"A.java", "  public static List<Order> findAll(String id) {", "findAll"},
		{"a.rs", "pub(crate) fn open(p: &Path) -> File {", "open"},
		{"a.rb", "  def self.build(x)", "build"},
		{"a.txt", "func X() {", ""},
	} {
		if got := declares(tc.path, tc.line); got != tc.want {
			t.Errorf("%s %q: %q, want %q", tc.path, tc.line, got, tc.want)
		}
	}
}

// Users of a changed signature come first, then what the change uses, then
// users of a changed body.
func TestFind_OrderAndScope(t *testing.T) {
	tree := files{
		"a/a.go":      "package a\n\nfunc Changed(n int) int {\n\treturn Helper(n)\n}\n\nfunc Body() {\n\tx()\n\ty()\n}\n",
		"a/helper.go": "package a\n\n// Helper doubles.\nfunc Helper(n int) int {\n\treturn n * 2\n}\n",
		"b/b.go":      "package b\n\nfunc use() {\n\ta.Changed(1)\n\ta.Body()\n}\n",
		"b/b_test.go": "package b\n\nfunc TestUse() {\n\ta.Changed(2)\n}\n",
		"c/c.go":      "package c\n\n// Changed is only named here.\nvar s = \"Changed\"\n",
		"secret/s.go": "package secret\n\nfunc s() { a.Changed(3) }\n",
	}
	d := diffOf("a/a.go", "@@ -1,9 +1,10 @@ package a\n package a\n \n-func Changed() int {\n-\treturn 1\n+func Changed(n int) int {\n+\treturn Helper(n)\n }\n \n func Body() {\n \tx()\n+\ty()\n }\n")
	got := find(t, tree, 1<<20, d)[0]
	want := "b/b.go: uses Changed\nb/b_test.go: uses Changed\na/helper.go: defines Helper"
	if why(got) != want { // Body's user is in the lines already shown for Changed
		t.Errorf("got:\n%s", why(got))
	}
	if got[2].Code != "// Helper doubles.\nfunc Helper(n int) int {\n\treturn n * 2\n}" || got[2].Start != 3 || got[2].End != 6 {
		t.Errorf("helper: %+v", got[2])
	}
	if small := find(t, tree, 100, d)[0]; len(small) == 0 || len(small) >= len(got) {
		t.Errorf("limit: %d excerpts", len(small))
	}
}

// A name defined in several places is resolved by its qualifier, or left out.
func TestFind_Ambiguous(t *testing.T) {
	tree := files{}
	for _, d := range []string{"p", "q", "r", "s"} {
		tree[d+"/"+d+".go"] = "package " + d + "\n\nfunc Open() {\n\t" + d + "()\n}\n"
	}
	qualified := diffOf("m/m.go", "@@ -0,0 +1,3 @@\n+func run() {\n+\tq.Open()\n+}\n")
	bare := diffOf("m/m.go", "@@ -0,0 +1,3 @@\n+func run() {\n+\tx.Open()\n+}\n")
	got := find(t, tree, 1<<20, qualified, bare)
	if why(got[0]) != "q/q.go: defines Open" || len(got[1]) != 0 {
		t.Errorf("qualified:\n%s\nbare:\n%s", why(got[0]), why(got[1]))
	}
}

// A field is shown with its struct; nothing the diff shows is repeated.
func TestFind_FieldAndShown(t *testing.T) {
	tree := files{
		"o.go": "package o\n\ntype Order struct {\n\tID    string\n\tTotal int64 // cents\n}\n",
		"n.go": "package o\n\nfunc pay(o Order) { send(o.Total) }\n\nfunc send(n int64) {}\n",
	}
	d := diffOf("n.go", "@@ -1,1 +1,5 @@\n package o\n \n+func pay(o Order) { send(o.Total) }\n+\n+func send(n int64) {}\n")
	got := find(t, tree, 1<<20, d)[0]
	if len(got) != 1 || !strings.HasPrefix(got[0].Code, "type Order struct {") || got[0].End != 6 {
		t.Errorf("got %+v", got)
	}
}

func TestFind_NothingToLookUp(t *testing.T) {
	if got := find(t, nil, 100, diffOf("README.md", "@@ -1 +1 @@\n-a\n+Some Words()\n"))[0]; got != nil {
		t.Errorf("got %+v", got)
	}
}

func TestCodeOnly(t *testing.T) {
	for _, tc := range []struct{ path, line, want string }{
		{"a.go", "f(`http://x`, Name) // Other", "f(\"\", Name) "},
		{"a.go", `f("a // b", 'c', Name)`, `f("", "", Name)`},
		{"a.ts", "f(`${Name}`)", "f(`${Name}`)"},
	} {
		if got := codeOnly(tc.path, tc.line); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.line, got, tc.want)
		}
	}
}
