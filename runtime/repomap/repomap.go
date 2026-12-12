// Package repomap turns a workspace directory into a per-file list of
// top-level symbols (ELR-1, M8.6, card m8-6a): Go files are parsed with
// the standard library for their top-level funcs, types, consts and
// vars, every other text file falls back to a line regex for top-level
// definitions. The inventory skips the usual noise — VCS dirs, vendored
// and build trees, binary files, files over 1 MiB — and is the input of
// the ranked render (card m8-6b) and the per-commit cache (card m8-6c).
package repomap

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	maxFileBytes = 1 << 20 // bigger files are skipped whole
	binaryPeek   = 8 << 10 // a NUL in the first 8 KiB marks a file binary
	sigChars     = 200     // a longer signature line is cut to this many chars
)

// pruneDirs are directory names the walk never enters.
var pruneDirs = map[string]bool{
	".git": true, ".hg": true, "node_modules": true, "vendor": true,
	"__pycache__": true, ".venv": true, "venv": true, "dist": true,
	"build": true, "target": true, ".next": true, "coverage": true,
}

// defRe matches a top-level definition at the start of a line in a
// non-Go language: the keyword, then the declared name.
var defRe = regexp.MustCompile(`^(func|function|fn|def|class|type|interface|trait|impl|struct|enum)\s+([A-Za-z_][A-Za-z0-9_]*)`)

// Symbol is one top-level declaration found in a file. Kind is the
// keyword that declared it ("func", "type", "const", "var", "def",
// "class", ...); Sig is the declaration's source line, trimmed and
// capped.
type Symbol struct {
	Name string
	Kind string
	Sig  string
}

// File is one inventoried file. Path is relative to the inventory root,
// slash-separated.
type File struct {
	Path    string
	Bytes   int
	Symbols []Symbol
}

// Inventory walks root and returns its files with their top-level
// symbols, sorted by Path. A missing (or non-directory) root is an
// error. Directories named pruneDirs are skipped, as are files over
// 1 MiB and binary files (a NUL byte in the first 8 KiB).
func Inventory(root string) ([]File, error) {
	fi, err := os.Stat(root)
	if err != nil {
		return nil, fmt.Errorf("repomap: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("repomap: %s is not a directory", root)
	}
	files := []File{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && pruneDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Size() > maxFileBytes {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(src[:min(len(src), binaryPeek)], 0) >= 0 {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		f := File{Path: filepath.ToSlash(rel), Bytes: len(src)}
		if strings.HasSuffix(d.Name(), ".go") {
			f.Symbols = goSymbols(src, f.Path)
		} else {
			f.Symbols = regexSymbols(src)
		}
		files = append(files, f)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}

// goSymbols parses src as Go and lists its top-level declarations: one
// symbol per func (methods by name, not receiver), one per type spec,
// one per const/var name. A parse error leaves the file with no
// symbols.
func goSymbols(src []byte, filename string) []Symbol {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil
	}
	lines := splitLines(src)
	out := []Symbol{}
	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			out = append(out, Symbol{
				Name: d.Name.Name,
				Kind: "func",
				Sig:  lineAt(lines, fset, d.Pos()),
			})
		case *ast.GenDecl:
			switch d.Tok {
			case token.TYPE:
				for _, spec := range d.Specs {
					ts, ok := spec.(*ast.TypeSpec)
					if !ok {
						continue
					}
					out = append(out, Symbol{
						Name: ts.Name.Name,
						Kind: "type",
						Sig:  lineAt(lines, fset, ts.Pos()),
					})
				}
			case token.CONST, token.VAR:
				kind := "var"
				if d.Tok == token.CONST {
					kind = "const"
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, n := range vs.Names {
						out = append(out, Symbol{
							Name: n.Name,
							Kind: kind,
							Sig:  lineAt(lines, fset, n.Pos()),
						})
					}
				}
			}
		}
	}
	return out
}

// regexSymbols lists the top-level definitions of a non-Go file: one
// symbol per line that starts with a definition keyword and a name.
func regexSymbols(src []byte) []Symbol {
	out := []Symbol{}
	for _, line := range bytes.Split(src, []byte("\n")) {
		m := defRe.FindSubmatch(line)
		if m == nil {
			continue
		}
		out = append(out, Symbol{
			Name: string(m[2]),
			Kind: string(m[1]),
			Sig:  cutSig(string(line)),
		})
	}
	return out
}

// lineAt returns the trimmed, capped source line at pos's line.
func lineAt(lines []string, fset *token.FileSet, pos token.Pos) string {
	line := fset.Position(pos).Line
	if line < 1 || line > len(lines) {
		return ""
	}
	return cutSig(lines[line-1])
}

// cutSig trims s and cuts it to at most sigChars runes.
func cutSig(s string) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > sigChars {
		return string(r[:sigChars])
	}
	return s
}

// splitLines splits src on "\n" into the file's source lines (line N
// is the element at N-1).
func splitLines(src []byte) []string {
	parts := bytes.Split(src, []byte("\n"))
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = string(p)
	}
	return out
}
