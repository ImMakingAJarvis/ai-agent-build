// Render renders the inventory into one compact ranked text (ELR-1,
// M8.6, card m8-6b): a header with the kept file and byte totals, the
// files ranked by symbol count, then each kept file's symbols — cut to
// a token budget. The budget is in tokens, estimated for the rendered
// text at 4 chars per token (len/4 rounded up). The output is the body
// a spawn brief carries at about brief_tokens (card m8-1b).
package repomap

import (
	"fmt"
	"sort"
	"strings"
)

// DefaultBudget is the default token budget for Render.
const DefaultBudget = 2000

// keepPath reports whether p equals one of the prefixes or lies under
// it. Prefixes are slash-separated and relative and may name a file.
func keepPath(p string, prefixes []string) bool {
	for _, pre := range prefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// filterFiles keeps the files under any of paths; an empty paths keeps
// every file.
func filterFiles(files []File, paths []string) []File {
	if len(paths) == 0 {
		return files
	}
	out := []File{}
	for _, f := range files {
		if keepPath(f.Path, paths) {
			out = append(out, f)
		}
	}
	return out
}

// rank orders files for the map: files with symbols first, by symbol
// count descending, then Bytes descending, then Path ascending; files
// without symbols after, by Path ascending.
func rank(files []File) []File {
	ranked := make([]File, len(files))
	copy(ranked, files)
	sort.SliceStable(ranked, func(i, j int) bool {
		ni, nj := len(ranked[i].Symbols), len(ranked[j].Symbols)
		if (ni > 0) != (nj > 0) {
			return ni > 0
		}
		if ni > 0 {
			if ni != nj {
				return ni > nj
			}
			if ranked[i].Bytes != ranked[j].Bytes {
				return ranked[i].Bytes > ranked[j].Bytes
			}
			return ranked[i].Path < ranked[j].Path
		}
		return ranked[i].Path < ranked[j].Path
	})
	return ranked
}

// estTokens estimates the tokens of a text of n chars at 4 chars per
// token, rounded up.
func estTokens(n int) int {
	return (n + 3) / 4
}

// Render renders files to a compact ranked text: kept to paths (empty
// keeps every file) and cut to budget tokens. The header is always
// present; the files section (a "files:" line, then one line per ranked
// file) and the symbols section (a "symbols:" line, then one line per
// symbol) are emitted only when non-empty, so an empty inventory renders
// just the header. When a line would push the estimate past budget the
// render stops and names what was dropped.
func Render(files []File, paths []string, budget int) string {
	kept := filterFiles(files, paths)
	ranked := rank(kept)

	total := 0
	for _, f := range kept {
		total += f.Bytes
	}
	header := fmt.Sprintf("repo map: %d files, %d KiB", len(kept), total/1024)

	type seg struct {
		line   string
		isFile bool
		isSym  bool
	}
	segs := []seg{}
	if len(ranked) > 0 {
		segs = append(segs, seg{line: "files:"})
		for i := range ranked {
			f := &ranked[i]
			l := fmt.Sprintf("  %s  %d B", f.Path, f.Bytes)
			if len(f.Symbols) > 0 {
				l += fmt.Sprintf("  %d syms", len(f.Symbols))
			}
			segs = append(segs, seg{line: l, isFile: true})
		}
	}
	totalSyms := 0
	for _, f := range ranked {
		totalSyms += len(f.Symbols)
	}
	if totalSyms > 0 {
		segs = append(segs, seg{line: "symbols:"})
		for i := range ranked {
			f := &ranked[i]
			for _, s := range f.Symbols {
				segs = append(segs, seg{line: fmt.Sprintf("  %s: %s", f.Path, s.Sig), isSym: true})
			}
		}
	}

	out := []string{header}
	cur := len(header)
	stop := len(segs)
	for i, s := range segs {
		next := cur + 1 + len(s.line) // +1 for the newline joining the lines
		if estTokens(next) > budget {
			stop = i
			break
		}
		out = append(out, s.line)
		cur = next
	}
	if stop < len(segs) {
		df, ds := 0, 0
		for i := stop; i < len(segs); i++ {
			if segs[i].isFile {
				df++
			}
			if segs[i].isSym {
				ds++
			}
		}
		if df > 0 || ds > 0 {
			out = append(out, fmt.Sprintf("  [cut: %d more files, %d more symbols]", df, ds))
		}
	}
	return strings.Join(out, "\n")
}
