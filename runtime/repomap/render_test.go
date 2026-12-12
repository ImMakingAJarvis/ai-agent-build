package repomap

import (
	"strings"
	"testing"
)

// syms builds n top-level func symbols named FA, FB, ... with matching
// signature lines.
func syms(n int) []Symbol {
	out := make([]Symbol, n)
	for i := range out {
		name := "F" + string(rune('A'+i))
		out[i] = Symbol{Name: name, Kind: "func", Sig: "func " + name + "()"}
	}
	return out
}

func TestRenderRanksBySymbols(t *testing.T) {
	files := []File{
		{Path: "zero.txt", Bytes: 10},
		{Path: "two.go", Bytes: 100, Symbols: syms(2)},
		{Path: "five.go", Bytes: 50, Symbols: syms(5)},
	}
	out := Render(files, nil, DefaultBudget)

	if !strings.Contains(out, "repo map: 3 files, 0 KiB") {
		t.Errorf("header missing or wrong:\n%s", out)
	}
	// Files with symbols first, by symbol count: 5, 2, then 0.
	i5 := strings.Index(out, "  five.go  50 B  5 syms")
	i2 := strings.Index(out, "  two.go  100 B  2 syms")
	i0 := strings.Index(out, "  zero.txt  10 B")
	if i5 < 0 || i2 < 0 || i0 < 0 {
		t.Fatalf("expected ranked file lines, got:\n%s", out)
	}
	if !(i5 < i2 && i2 < i0) {
		t.Errorf("files not in 5,2,0 order:\n%s", out)
	}
	// Symbols follow the ranked file order.
	isym := strings.Index(out, "symbols:")
	if isym < 0 {
		t.Fatalf("missing symbols: section:\n%s", out)
	}
	i5s := strings.Index(out, "  five.go: func FA()")
	i2s := strings.Index(out, "  two.go: func FA()")
	if !(i5s >= 0 && i2s >= 0 && i5s > isym && i5s < i2s) {
		t.Errorf("symbols not in ranked file order:\n%s", out)
	}
	// A big budget drops nothing: no cut line.
	if strings.Contains(out, "[cut:") {
		t.Errorf("unexpected cut line at the default budget:\n%s", out)
	}
}

func TestRenderPathsPrefix(t *testing.T) {
	files := []File{
		{Path: "a/x.go", Bytes: 10, Symbols: syms(1)},
		{Path: "a/b/y.go", Bytes: 20, Symbols: syms(1)},
		{Path: "a.txt", Bytes: 30, Symbols: syms(1)},
		{Path: "c/z.go", Bytes: 40, Symbols: syms(1)},
	}
	out := Render(files, []string{"a"}, DefaultBudget)

	if !strings.Contains(out, "repo map: 2 files, 0 KiB") {
		t.Errorf("expected exactly the a/ subtree kept, got:\n%s", out)
	}
	for _, want := range []string{"a/x.go", "a/b/y.go"} {
		if !strings.Contains(out, want) {
			t.Errorf("prefix render missing %s:\n%s", want, out)
		}
	}
	// a.txt is under the name "a" but not under the prefix a/; c/ is
	// outside it. Neither is kept.
	for _, drop := range []string{"a.txt", "c/z.go"} {
		if strings.Contains(out, drop) {
			t.Errorf("prefix render kept %s:\n%s", drop, out)
		}
	}
}

func TestRenderTinyBudgetCuts(t *testing.T) {
	files := []File{
		{Path: "a.go", Bytes: 10, Symbols: []Symbol{{Name: "A", Kind: "func", Sig: "func A() x"}}},
		{Path: "b.go", Bytes: 20, Symbols: []Symbol{{Name: "B", Kind: "func", Sig: "func B() y"}}},
		{Path: "c.go", Bytes: 30, Symbols: []Symbol{{Name: "C", Kind: "func", Sig: "func C() z"}}},
	}
	// All three have one symbol, so they rank by Bytes: c, b, a. A
	// 20-token (80-char) budget fits the header, "files:", and the c and
	// b file lines, then stops before a — dropping a's file line and all
	// three symbol lines (the symbols section never opens).
	out := Render(files, nil, 20)
	want := "repo map: 3 files, 0 KiB\nfiles:\n  c.go  30 B  1 syms\n  b.go  20 B  1 syms\n  [cut: 1 more files, 3 more symbols]"
	if out != want {
		t.Errorf("tiny budget render mismatch:\ngot:\n%s\nwant:\n%s", out, want)
	}
}

func TestRenderEmpty(t *testing.T) {
	out := Render([]File{}, nil, DefaultBudget)
	want := "repo map: 0 files, 0 KiB"
	if out != want {
		t.Errorf("empty inventory render = %q, want %q", out, want)
	}
}
