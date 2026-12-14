// The notes viewer: a read-only HTTP face over the agent's own notes tree
// (notes/conversations, notes/agent, notes/audits, ...). It exists so a job
// can *link* its notes instead of saying "see notes" — Nathan reads the
// message on his phone and clicks through to the actual text.
//
// GET /notes            the index: every .md under the notes root, newest first
// GET /notes/{path...}  one file, rendered, with a #anchor per heading
//
// The root is NOTES_DIR (default /home/agent/ai-agent-build/notes), mounted
// read-only into the container. Nothing here writes.
package dashboard

import (
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// notesState is the notes viewer's slice of the Server.
type notesState struct {
	root    *os.Root // sandbox: every read goes through it, escapes are refused
	dir     string   // the root path, for the page's "where this comes from" line
	linkB   string   // base URL links are built from (no trailing slash)
	unavail string   // set when the root could not be opened; the page says so
}

// defaultNotesDir is where the agent's notes live on the host. The dashboard
// container bind-mounts it read-only (docker-compose.yml); a host run of the
// dashboard reads the same path directly.
const defaultNotesDir = "/home/agent/ai-agent-build/notes"

// maxNotesFiles bounds the index walk — the notes tree grows one file a day
// and the index shows the newest, not all of history.
const maxNotesFiles = 400

func initNotes() *notesState {
	dir := os.Getenv("NOTES_DIR")
	if strings.TrimSpace(dir) == "" {
		dir = defaultNotesDir
	}
	ns := &notesState{dir: dir, linkB: notesLinkBase()}
	root, err := os.OpenRoot(dir)
	if err != nil {
		// A missing mount must not take the dashboard down: the page reports
		// it and every other page keeps working.
		ns.unavail = err.Error()
		return ns
	}
	ns.root = root
	return ns
}

// notesLinkBase is the address links in notifications are built from. It is
// the box's LAN address, never localhost (standing rule).
func notesLinkBase() string {
	if u := strings.TrimSpace(os.Getenv("JARVIS_DASHBOARD_URL")); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "http://111.1.2.27:8080"
}

// notesEntry is one file in the index.
type notesEntry struct {
	Path    string    // relative to the notes root, slash-separated
	Title   string    // first "# " heading, else the file name
	Mod     time.Time // mtime, for sorting
	ModText string    // the same, "2006-01-02 15:04 UTC", no-JS fallback
	ModISO  string    // the same, RFC3339 — the page localises it client-side
	Size    int64
	AgeSecs int64
}

// notesIndexPage is the render data for GET /notes.
type notesIndexPage struct {
	LinkBase  string
	RootDir   string
	Unavail   string
	Entries   []notesEntry
	Truncated bool
}

// notesFilePage is the render data for GET /notes/{path...}.
type notesFilePage struct {
	LinkBase string
	RelPath  string
	Absolute string // the URL of this file, for the copy-link line
	Body     template.HTML
	Mod      string // "2006-01-02 15:04 UTC", no-JS fallback
	ModISO   string // RFC3339, localised client-side
	Size     int64
	Err      string
}

// handleNotesIndex lists the notes tree, newest first.
func (ns *notesState) handleNotesIndex(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page := notesIndexPage{
			LinkBase: ns.linkB,
			RootDir:  ns.dir,
			Unavail:  ns.unavail,
		}
		if ns.root != nil {
			entries, trunc, err := ns.walk()
			if err != nil {
				page.Unavail = err.Error()
			}
			page.Entries, page.Truncated = entries, trunc
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if err := s.tmpl.ExecuteTemplate(w, "notes.html", page); err != nil {
			http.Error(w, "render error", http.StatusInternalServerError)
		}
	}
}

// walk collects every .md under the root, newest first. The walk goes through
// root.FS(), so it cannot leave the notes tree even via a symlink.
func (ns *notesState) walk() ([]notesEntry, bool, error) {
	var all []notesEntry
	var truncated bool
	err := fs.WalkDir(ns.root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == "." {
				return err
			}
			return nil // an unreadable corner is not the whole page's problem
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(path.Base(p), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".md") {
			return nil
		}
		if len(all) >= maxNotesFiles {
			truncated = true
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		all = append(all, notesEntry{
			Path:  p,
			Title: notesTitle(ns.root, p, path.Base(p)),
			Mod:   info.ModTime(),
			Size:  info.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Mod.After(all[j].Mod) })
	now := time.Now()
	for i := range all {
		// The server renders UTC; the page swaps in the viewer's local time
		// from ModISO (standing rule: never show raw UTC to the owner).
		all[i].ModText = all[i].Mod.UTC().Format("2006-01-02 15:04 UTC")
		all[i].ModISO = all[i].Mod.UTC().Format(time.RFC3339)
		all[i].AgeSecs = int64(now.Sub(all[i].Mod).Seconds())
	}
	return all, truncated, nil
}

// notesTitle is the file's first "# " heading, else its name.
func notesTitle(root *os.Root, rel, name string) string {
	f, err := root.Open(rel)
	if err != nil {
		return name
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := f.Read(buf)
	for _, line := range strings.Split(string(buf[:n]), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimLeft(line, "#"))
		}
	}
	return name
}

// handleNotesFile renders one markdown file. The path comes from the URL, so
// every read goes through the os.Root sandbox — "..", symlinks out and
// absolute paths are refused by Open, and non-.md is refused here.
func (ns *notesState) handleNotesFile(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.PathValue("path"), "/")
		page := notesFilePage{
			LinkBase: ns.linkB,
			RelPath:  rel,
			Absolute: ns.linkB + ns.notesRelURL(rel),
		}
		// fail writes the status and the page in one step: a bad path is a
		// 404, not a 200 with an error paragraph in it.
		fail := func(status int, msg string) {
			page.Err = msg
			w.WriteHeader(status)
			renderNotesPage(w, s, page)
		}
		if ns.root == nil {
			fail(http.StatusInternalServerError,
				"the notes root "+ns.dir+" is not readable here: "+ns.unavail)
			return
		}
		if rel == "" || !strings.HasSuffix(strings.ToLower(rel), ".md") {
			fail(http.StatusBadRequest, "not a markdown note: "+rel)
			return
		}
		f, err := ns.root.Open(rel)
		if err != nil {
			fail(http.StatusNotFound, "no note at "+rel)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err == nil {
			page.Mod = info.ModTime().UTC().Format("2006-01-02 15:04 UTC")
			page.ModISO = info.ModTime().UTC().Format(time.RFC3339)
			page.Size = info.Size()
		}
		body, err := io.ReadAll(io.LimitReader(f, 2<<20))
		if err != nil {
			fail(http.StatusInternalServerError, "read failed: "+err.Error())
			return
		}
		page.Body = template.HTML(renderNotesMarkdown(string(body)))
		renderNotesPage(w, s, page)
	}
}

func renderNotesPage(w http.ResponseWriter, s *Server, page notesFilePage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.tmpl.ExecuteTemplate(w, "notesfile.html", page); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

// --- the markdown subset the notes use -------------------------------------
//
// Notes are plain markdown written by the agent: headings, paragraphs, lists,
// fenced code, quotes, bold, inline code and links. This renders exactly that
// subset — no external dependency, and everything is HTML-escaped before any
// tag is introduced, so a note can never inject markup.

var (
	notesInlineRe = regexp.MustCompile("`[^`]+`|\\[[^\\]]+\\]\\([^)\\s]+\\)|https?://[^\\s<>\"')]+")
	notesBoldRe   = regexp.MustCompile(`\*\*([^*]+)\*\*`)
)

// renderNotesMarkdown turns a note into HTML, giving every heading an id so
// a section can be linked (see noteAnchor, mirrored by `jarvis-notes link`).
func renderNotesMarkdown(src string) string {
	var out strings.Builder
	seen := map[string]int{}
	listTag := ""
	inCode := false
	closeList := func() {
		if listTag != "" {
			out.WriteString("</" + listTag + ">\n")
			listTag = ""
		}
	}

	for _, line := range strings.Split(src, "\n") {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "```") {
			closeList()
			if inCode {
				out.WriteString("</code></pre>\n")
				inCode = false
			} else {
				out.WriteString("<pre><code>")
				inCode = true
			}
			continue
		}
		if inCode {
			out.WriteString(html.EscapeString(line))
			out.WriteByte('\n')
			continue
		}
		if trimmed == "" {
			closeList()
			continue
		}
		if strings.HasPrefix(trimmed, "> ") {
			closeList()
			out.WriteString("<blockquote>" + notesInline(trimmed[2:]) + "</blockquote>\n")
			continue
		}
		if h := notesHeadingLevel(trimmed); h > 0 {
			closeList()
			text := strings.TrimSpace(trimmed[h:])
			id := notesUniqueAnchor(text, seen)
			fmt.Fprintf(&out, "<h%d id=\"%s\">%s</h%d>\n", h, id, notesInline(text), h)
			continue
		}
		if text, tag, ok := notesListItem(trimmed); ok {
			if listTag != tag {
				closeList()
				out.WriteString("<" + tag + ">\n")
				listTag = tag
			}
			out.WriteString("<li>" + notesInline(text) + "</li>\n")
			continue
		}
		closeList()
		out.WriteString("<p>" + notesInline(trimmed) + "</p>\n")
	}
	closeList()
	if inCode {
		out.WriteString("</code></pre>\n")
	}
	return out.String()
}

// notesUniqueAnchor keeps heading ids unique by suffixing -2, -3, ... the
// notes repeat "## Open" and "## Done" across a day's sections.
func notesUniqueAnchor(text string, seen map[string]int) string {
	id := noteAnchor(text)
	if id == "" {
		id = "section"
	}
	if n, ok := seen[id]; ok {
		seen[id] = n + 1
		return fmt.Sprintf("%s-%d", id, n+1)
	}
	seen[id] = 1
	return id
}

// noteAnchor is the fragment a heading gets. The rule is deliberately tiny —
// lowercase, then every run of characters outside [a-z0-9] collapses to a
// single "-", trimmed — and `jarvis-notes link` (scripts/jarvis-notes)
// implements the same rule, so a link can be built without reading the file.
// Change one and change the other.
func noteAnchor(heading string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(heading) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// notesHeadingLevel returns the heading level (1-6) or 0.
func notesHeadingLevel(s string) int {
	n := 0
	for n < len(s) && s[n] == '#' {
		n++
	}
	if n == 0 || n > 6 {
		return 0
	}
	if n == len(s) || s[n] != ' ' {
		return 0
	}
	return n
}

// notesListItem splits a "- item" / "1. item" line.
func notesListItem(s string) (text, tag string, ok bool) {
	if rest, ok2 := strings.CutPrefix(s, "- "); ok2 {
		return strings.TrimSpace(rest), "ul", true
	}
	if rest, ok2 := strings.CutPrefix(s, "* "); ok2 {
		return strings.TrimSpace(rest), "ul", true
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && s[i] == '.' && s[i+1] == ' ' {
		return strings.TrimSpace(s[i+2:]), "ol", true
	}
	return "", "", false
}

// notesInline escapes first, then marks up code spans, markdown links and
// bare URLs, then bold. One pass over a combined pattern, so an autolinked
// URL can never be swallowed by the link rule that follows it.
func notesInline(s string) string {
	s = html.EscapeString(s)
	s = notesInlineRe.ReplaceAllStringFunc(s, func(m string) string {
		switch {
		case strings.HasPrefix(m, "`"):
			return "<code>" + m[1:len(m)-1] + "</code>"
		case strings.HasPrefix(m, "["):
			sub := regexp.MustCompile(`\[([^\]]+)\]\(([^)\s]+)\)`).FindStringSubmatch(m)
			if sub == nil {
				return m
			}
			if !notesSafeURL(sub[2]) {
				return m
			}
			return `<a href="` + sub[2] + `" rel="noopener">` + sub[1] + `</a>`
		default:
			return `<a href="` + m + `" rel="noopener">` + m + `</a>`
		}
	})
	return notesBoldRe.ReplaceAllString(s, "<strong>$1</strong>")
}

// notesSafeURL allows only schemes that cannot run code in the page.
func notesSafeURL(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "mailto:")
}

// notesRelURL is the path a note is served at. `jarvis-notes link` prints the
// same shape, so the page and the CLI cannot drift on it.
func (ns *notesState) notesRelURL(rel string) string {
	return "/notes/" + strings.TrimPrefix(path.Clean("/"+rel), "/")
}
