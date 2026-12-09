package repomap

import (
	"os"
	"path/filepath"
	"sort"
	"testing"
)

const goSrc = `package demo

var Greeting = "hello"

type Greeter struct {
	Name string
}

func (g *Greeter) Hello() string { return g.Name }

func main() { _ = Greeting }
`

const pySrc = `import os


class Widget:
    pass


def make():
    return Widget()
`

const jsSrc = `class Greeter {
  hello() {}
}

function greet() {
  return new Greeter();
}
`

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, files []File, path string) File {
	t.Helper()
	for _, f := range files {
		if f.Path == path {
			return f
		}
	}
	t.Fatalf("file %s not in inventory", path)
	return File{}
}

func sym(t *testing.T, f File, name, kind, sig string) {
	t.Helper()
	for _, s := range f.Symbols {
		if s.Name == name {
			if s.Kind != kind {
				t.Errorf("%s %s: kind %q, want %q", f.Path, name, s.Kind, kind)
			}
			if s.Sig != sig {
				t.Errorf("%s %s: sig %q, want %q", f.Path, name, s.Sig, sig)
			}
			return
		}
	}
	t.Errorf("%s: symbol %s not found", f.Path, name)
}

func TestInventoryGo(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "demo.go", goSrc)
	files, err := Inventory(dir)
	if err != nil {
		t.Fatal(err)
	}
	f := find(t, files, "demo.go")
	if f.Bytes != len(goSrc) {
		t.Errorf("Bytes %d, want %d", f.Bytes, len(goSrc))
	}
	if len(f.Symbols) != 4 {
		t.Fatalf("got %d symbols, want 4: %v", len(f.Symbols), f.Symbols)
	}
	sym(t, f, "Greeting", "var", `var Greeting = "hello"`)
	sym(t, f, "Greeter", "type", "type Greeter struct {")
	sym(t, f, "Hello", "func", "func (g *Greeter) Hello() string { return g.Name }")
	sym(t, f, "main", "func", "func main() { _ = Greeting }")
}

func TestInventoryOtherLanguages(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "widgets.py", pySrc)
	write(t, dir, "greeter.js", jsSrc)
	files, err := Inventory(dir)
	if err != nil {
		t.Fatal(err)
	}
	py := find(t, files, "widgets.py")
	if len(py.Symbols) != 2 {
		t.Fatalf("python: got %d symbols, want 2: %v", len(py.Symbols), py.Symbols)
	}
	sym(t, py, "Widget", "class", "class Widget:")
	sym(t, py, "make", "def", "def make():")
	js := find(t, files, "greeter.js")
	if len(js.Symbols) != 2 {
		t.Fatalf("js: got %d symbols, want 2: %v", len(js.Symbols), js.Symbols)
	}
	sym(t, js, "Greeter", "class", "class Greeter {")
	sym(t, js, "greet", "function", "function greet() {")
}

func TestInventorySkips(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, ".git/config", "[core]\n")
	write(t, dir, "notes.txt", "plain text\nnothing to parse here\n")
	big := make([]byte, 2<<20)
	for i := range big {
		big[i] = 'x'
	}
	p := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(p, big, 0o644); err != nil {
		t.Fatal(err)
	}
	bin := []byte{0x7f, 'E', 'L', 'F', 0, 1, 2, 3, 't', 'e', 'x', 't'}
	if err := os.WriteFile(filepath.Join(dir, "binary.bin"), bin, 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := Inventory(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	for _, absent := range []string{".git/config", "big.bin", "binary.bin"} {
		for _, p := range paths {
			if p == absent {
				t.Errorf("%s should be absent from the inventory", absent)
			}
		}
	}
	if !sort.StringsAreSorted(paths) {
		t.Errorf("paths not sorted: %v", paths)
	}
	notes := find(t, files, "notes.txt")
	if notes.Bytes != len("plain text\nnothing to parse here\n") {
		t.Errorf("notes.txt Bytes %d, want %d", notes.Bytes, len("plain text\nnothing to parse here\n"))
	}
	if len(notes.Symbols) != 0 {
		t.Errorf("notes.txt should have no symbols, got %v", notes.Symbols)
	}
}

func TestInventoryMissingRoot(t *testing.T) {
	if _, err := Inventory(filepath.Join(t.TempDir(), "no-such-dir")); err == nil {
		t.Fatal("want an error for a missing root")
	}
}
