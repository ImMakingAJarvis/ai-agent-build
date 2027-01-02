package superagent

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Guard is the safety layer for the Super Agent (the NoBrakes philosophy:
// fail-safe defaults, the agent degrades to "blocked, try another way" and
// never to "did something destructive"). It confines file tools and the
// shell to the work directory and blocks a small list of catastrophic
// commands. It is checked BEFORE any command runs; a blocked action is
// reported to the model as an observation so it can adapt.
type Guard struct {
	WorkDir   string   // shell cwd and root for path confinement
	ExtraDirs []string // additional roots the file tools may touch
	Disabled  bool     // tests only: skip every check
}

// blockedPatterns are command-level blocks. Order matters only for the
// message: the first match wins.
var blockedPatterns = []struct {
	re     *regexp.Regexp
	reason string
}{
	{regexp.MustCompile(`\b(reboot|shutdown|halt|poweroff)\b`), "reboot/shutdown is not allowed"},
	{regexp.MustCompile(`\bagent-reboot\b`), "reboot is not allowed"},
	{regexp.MustCompile(`\bsudo\b`), "sudo is not allowed from a round"},
	{regexp.MustCompile(`docker\s+compose\s+(stop|restart|kill|rm)\b[^|;&]*\b(engine|planner|plugind|loopd|switchboard|wake-queue|jobsd|resourced|rabbitmq|redis|postgres|memory)\b`), "stopping a core service is not allowed from a round"},
	{regexp.MustCompile(`\bdocker\s+(stop|kill|rm)\b[^|;&]*\b(engine|planner|plugind|loopd|switchboard|wake-queue|jobsd|resourced|rabbitmq|redis|postgres|memory)\b`), "stopping a core service is not allowed from a round"},
	{regexp.MustCompile(`\bsystemctl\s+(stop|restart|disable|mask|kill)\s+(jarvis-[a-z0-9-]+|loopd|plugind|engine|resourced|switchboard)`), "stopping a core service is not allowed from a round"},
	{regexp.MustCompile(`/run/docker\.sock|/var/run/docker\.sock`), "the docker socket is not allowed from a round"},
	{regexp.MustCompile(`\bjarvis-jobs\s+(finish|purge|enqueue|wake|refresh|delete|rm)\b`), "a round yields through the rabbitmq tool, not by hand (invariant 8)"},
	{regexp.MustCompile(`\bmkfs(\.\w+)?\b`), "filesystem formatting is not allowed"},
	{regexp.MustCompile(`\b(fdisk|parted|wipefs)\b`), "disk partitioning is not allowed"},
	{regexp.MustCompile(`\bdd\b[^|;&]*\bof=/dev/`), "writing to a raw device is not allowed"},
	{regexp.MustCompile(`>{1,2}\s*/dev/(sd|nvme|hd|vd|mmcblk)`), "writing to a raw device is not allowed"},
	{regexp.MustCompile(`:\s*\(\s*\)\s*\{?\s*:\s*\|\s*:`), "fork bomb is not allowed"},
	{regexp.MustCompile(`\bsudo\b.*\b(rm|mkfs|dd|reboot|shutdown)\b`), "destructive sudo is not allowed"},
}

// treesRoot holds the per-job worktrees (specs/jarvis-worktree.md). It sits
// next to the job store but is where a round does its work.
const treesRoot = "/var/lib/jarvis/trees"

var (
	storeWrite     = regexp.MustCompile(`(>|tee\s|rm\s|mv\s|cp\s|sed\s+-i|truncate\s|chmod\s)`)
	harmlessOutput = regexp.MustCompile(`[0-9&]?>{1,2}\s*(&[0-9-]|/dev/null\b)`)
)

// storeScan returns cmd without the parts that look like a job-store write but
// are not one: paths inside a worktree, and redirects such as 2>&1 or
// >/dev/null. The worktree decision uses the resolved path: a lexical path
// that stays under treesRoot can still escape through a symlink or "..".
func storeScan(cmd string) string {
	return storeScanRoot(cmd, treesRoot)
}

// storeScanRoot is storeScan with an explicit root, so the canonicalization
// cases can be tested without touching the live trees directory.
func storeScanRoot(cmd, root string) string {
	treePath := regexp.MustCompile(regexp.QuoteMeta(root) + `/[^\s;|&]*`)
	root = canonicalRoot(root)
	cmd = treePath.ReplaceAllStringFunc(cmd, func(p string) string {
		path := strings.Trim(p, `"'`)
		if resolved, ok := resolveSymlinks(path); ok && pathWithin(resolved, root) {
			return "tree"
		}
		return p
	})
	return harmlessOutput.ReplaceAllString(cmd, " ")
}

// commandStorePath checks literal path fields as well as the raw strings in
// storeScan. In particular, a relative ".." path or a symlink outside the
// trees root can otherwise reach the job store without naming it. This is
// deliberately a bounded scanner, not a shell parser: quoted paths with
// whitespace and command substitution remain outside its coverage.
func commandStorePath(cmd, workDir, dir string) bool {
	workDir = canonicalRoot(workDir)
	dir = canonicalRoot(dir)
	jarvisRoot := canonicalRoot("/var/lib/jarvis")
	treeRoot := canonicalRoot(treesRoot)
	fields := strings.Fields(cmd)
	for i, field := range fields {
		p := shellPath(field)
		if p == "" {
			continue
		}
		pathLike := strings.ContainsAny(p, "/.")
		if isRedirect(field) && p != "" {
			pathLike = true
		}
		if i > 0 && (isRedirect(fields[i-1]) || fields[i-1] == "tee") {
			pathLike = true
		}
		if !pathLike {
			continue
		}
		abs := p
		if !filepath.IsAbs(abs) {
			abs = workDir + string(filepath.Separator) + p
		}
		resolved, ok := resolveSymlinks(abs)
		if !ok {
			continue
		}
		// Keep the same own-worktree exception as storeScan, even when the
		// configured store is the parent of treesRoot.
		if pathWithin(resolved, treeRoot) {
			continue
		}
		if pathWithin(resolved, dir) {
			return true
		}
		if pathWithin(resolved, jarvisRoot) {
			return true
		}
	}
	return false
}

// shellPath removes the small amount of shell punctuation that can be
// attached to a literal path in a command field.
func shellPath(field string) string {
	if i := strings.Index(field, ">"); i > 0 && strings.Trim(field[:i], "0123456789") == "" {
		field = field[i:]
	}
	field = strings.TrimLeft(field, ">&")
	return strings.Trim(field, "\"'`,;()[]{}<>&")
}

// isRedirect recognizes >, >> and their numbered forms, but not 2>&1 or
// >&2, which are output duplication rather than a file write.
func isRedirect(field string) bool {
	field = strings.TrimLeft(field, "0123456789")
	field = strings.TrimPrefix(field, "&")
	if !strings.HasPrefix(field, ">") {
		return false
	}
	rest := strings.TrimLeft(field, ">")
	if strings.HasPrefix(rest, "&") && len(rest) > 1 &&
		(rest[1] == '-' || (rest[1] >= '0' && rest[1] <= '9')) {
		return false
	}
	return true
}

// CheckCommand vets a shell command. It returns the block reason and true
// when the command must not run.
func (g *Guard) CheckCommand(cmd string) (string, bool) {
	if g.Disabled {
		return "", false
	}
	c := strings.TrimSpace(cmd)
	for _, p := range blockedPatterns {
		if p.re.MatchString(c) {
			return p.reason, true
		}
	}
	dir := os.Getenv("JARVIS_DATA_DIR")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			home = "/home/agent"
		}
		dir = filepath.Join(home, ".local", "share", "jarvis")
	}
	sc := storeScan(c)
	rawStorePath := strings.Contains(sc, dir) || strings.Contains(sc, "/var/lib/jarvis") ||
		strings.Contains(sc, "$JARVIS_DATA_DIR") || strings.Contains(sc, "${JARVIS_DATA_DIR}")
	if storeWrite.MatchString(sc) && (rawStorePath || commandStorePath(c, g.WorkDir, dir)) {
		return "writing into the job store is not allowed from a round", true
	}
	// Recursive rm of an absolute path outside the work dir: the classic
	// "rm -rf /home" accident. Relative paths stay allowed — they resolve
	// inside the work dir.
	if rmTarget, ok := recursiveRmOutside(c, g.WorkDir); ok {
		return "recursive delete outside the work dir (" + rmTarget + ") is not allowed", true
	}
	// Never push to main/master directly (repo git rule).
	if strings.Contains(c, "git push") && pushToDefaultBranch(c) {
		return "pushing to main/master is not allowed", true
	}
	return "", false
}

// recursiveRmOutside finds an rm with a recursive flag whose target is an
// absolute path not under root. It reports the first offending target.
func recursiveRmOutside(cmd, root string) (string, bool) {
	fields := strings.Fields(cmd)
	root = filepath.Clean(root)
	for i, f := range fields {
		if f != "rm" {
			continue
		}
		rec := false
		var targets []string
		for _, a := range fields[i+1:] {
			if strings.HasPrefix(a, "-") && strings.ContainsAny(a, "rR") {
				rec = true
			} else if !strings.HasPrefix(a, "-") {
				targets = append(targets, a)
			} else {
				// a flag after the first positional (e.g. "rm -rf a -v b"):
				// stop scanning this rm.
				break
			}
		}
		if !rec {
			continue
		}
		for _, t := range targets {
			t = strings.Trim(t, `"'`)
			if !filepath.IsAbs(t) {
				continue
			}
			if !strings.HasPrefix(filepath.Clean(t), root+string(filepath.Separator)) && filepath.Clean(t) != root {
				return t, true
			}
		}
	}
	return "", false
}

func pushToDefaultBranch(cmd string) bool {
	for _, br := range []string{" main", " master", "origin main", "origin master", ":main", ":master", "HEAD:main", "HEAD:master"} {
		if strings.Contains(cmd, br) {
			return true
		}
	}
	return false
}

// CheckPath confines a file-tool path to the work dir (plus ExtraDirs).
// It returns the cleaned, symlink-resolved absolute path and a block reason
// when the path escapes the roots. Resolution happens before Clean so a
// symlink followed by ".." is handled in the kernel's order.
func (g *Guard) CheckPath(p string) (string, string, bool) {
	if g.Disabled {
		return filepath.Clean(p), "", false
	}
	// Relative paths are relative to the work dir, not the process CWD.
	// Do not use filepath.Join here: it cleans ".." before symlinks are
	// resolved and can hide an escape.
	var abs string
	if filepath.IsAbs(p) {
		abs = p
	} else {
		workDir := g.WorkDir
		if !filepath.IsAbs(workDir) {
			wd, err := filepath.Abs(workDir)
			if err != nil {
				return "", "path escapes the work dir", true
			}
			workDir = wd
		}
		abs = workDir + string(filepath.Separator) + p
	}
	resolved, ok := resolveSymlinks(abs)
	if !ok {
		return "", "path cannot be resolved", true
	}
	abs = resolved
	roots := append([]string{g.WorkDir}, g.ExtraDirs...)
	for _, r := range roots {
		r = canonicalRoot(r)
		if pathWithin(abs, r) {
			return abs, "", false
		}
	}
	return "", "path escapes the work dir", true
}

// canonicalRoot resolves a root without first cleaning away meaningful
// ".." components. Relative roots are made absolute because they are trusted
// configuration, not paths supplied by the model.
func canonicalRoot(root string) string {
	if !filepath.IsAbs(root) {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	if resolved, ok := resolveSymlinks(root); ok {
		return resolved
	}
	return filepath.Clean(root)
}

// pathWithin reports whether path is root or one of its descendants. Both
// paths must already be canonical; filepath.Rel also handles root="/".
func pathWithin(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveSymlinks reports p with its symlinks resolved. EvalSymlinks needs
// the whole path to exist, but a file tool may point at a file that does not
// exist yet. On a missing path, resolve the deepest existing ancestor using
// the original (not cleaned) path and re-attach the missing tail. Keeping the
// original prefix is important when a symlink is followed by "..".
func resolveSymlinks(p string) (string, bool) {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved, true
	}
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] != os.PathSeparator {
			continue
		}
		prefix := p[:i]
		if prefix == "" {
			prefix = string(os.PathSeparator)
		}
		if resolved, err := filepath.EvalSymlinks(prefix); err == nil {
			tail := p[i+1:]
			if tail == "" {
				return resolved, true
			}
			return filepath.Join(resolved, tail), true
		}
	}
	return "", false
}
