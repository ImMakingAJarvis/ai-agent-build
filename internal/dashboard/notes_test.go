package dashboard

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// newNotesServer builds a dashboard Server whose notes root is a temp tree
// holding the given files (path → content).
func newNotesServer(t *testing.T, files map[string]string) *Server {
	t.Helper()
	dir := t.TempDir()
	for rel, body := range files {
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("NOTES_DIR", dir)
	t.Setenv("JARVIS_DASHBOARD_URL", "http://111.1.2.27:8080")
	s := &Server{notes: initNotes()}
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	s.tmpl = tmpl
	return s
}

func getNotes(t *testing.T, s *Server, url string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", url, nil))
	return w
}

// TestNotesIndexListsNotes is the page Nathan lands on when a job links the
// notes index instead of naming a file.
func TestNotesIndexListsNotes(t *testing.T) {
	s := newNotesServer(t, map[string]string{
		"conversations/agent-2026-12-12.md": "# Agent notes\n\n## 09:05 something\n",
		"agent/done.md":                     "# Done\n\n- shipped a thing\n",
		"agent/notmarkdown.txt":             "ignore me\n",
	})
	res := getNotes(t, s, "/notes")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", res.Code, res.Body.String())
	}
	body := res.Body.String()
	for _, want := range []string{
		"Agent notes",
		"/notes/conversations/agent-2026-12-12.md",
		"Done",
		"jarvis-notes link",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if strings.Contains(body, "notmarkdown.txt") {
		t.Error("index listed a non-markdown file")
	}
}

// TestNotesTimesAreLocalisableClientSide: standing rule — the owner never
// sees raw UTC. The server emits an RFC3339 data-ts the page script swaps for
// the viewer's local time; the server text stays only as a UTC-labelled
// no-JS fallback.
func TestNotesTimesAreLocalisableClientSide(t *testing.T) {
	s := newNotesServer(t, map[string]string{
		"conversations/agent-2026-12-12.md": "# Agent notes\n",
	})
	res := getNotes(t, s, "/notes")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	body := res.Body.String()
	m := regexp.MustCompile(`data-ts="([^"]+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("index has no data-ts timestamp:\n%s", body)
	}
	if _, err := time.Parse(time.RFC3339, m[1]); err != nil {
		t.Errorf("data-ts %q is not RFC3339: %v", m[1], err)
	}
	if !strings.Contains(body, "querySelectorAll('span.ts[data-ts]')") {
		t.Error("index has no localisation script")
	}
	if !strings.Contains(body, "UTC") {
		t.Error("no-JS fallback is not labelled UTC")
	}

	res = getNotes(t, s, "/notes/conversations/agent-2026-12-12.md")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	if !strings.Contains(res.Body.String(), `data-ts="`) {
		t.Error("file page has no data-ts timestamp")
	}
}

// TestNotesRendersFileWithHeadingAnchors is the actual point of the page: a
// job links a section and Nathan's browser scrolls to it.
func TestNotesRendersFileWithHeadingAnchors(t *testing.T) {
	s := newNotesServer(t, map[string]string{
		"conversations/agent-2026-12-12.md": "# Agent notes\n\n" +
			"## 00:55 ELR-80 B3 after Gate A (sonnet)\n- Did: could not measure.\n",
	})
	res := getNotes(t, s, "/notes/conversations/agent-2026-12-12.md")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	body := res.Body.String()
	if !strings.Contains(body, `id="00-55-elr-80-b3-after-gate-a-sonnet"`) {
		t.Errorf("no anchor for the heading:\n%s", body)
	}
	if !strings.Contains(body, "could not measure.") {
		t.Error("heading text not rendered")
	}
	if !strings.Contains(body, "<li>Did: could not measure.</li>") {
		t.Error("list item not rendered")
	}
}

// TestNotesRefusesEscapesAndNonMarkdown: the path comes off the URL, so the
// sandbox has to hold. A 200 here would be a read primitive over the host.
func TestNotesRefusesEscapesAndNonMarkdown(t *testing.T) {
	s := newNotesServer(t, map[string]string{
		"conversations/agent-2026-12-12.md": "# Agent notes\n",
		"secret.txt":                        "not markdown\n",
	})
	for _, url := range []string{
		"/notes/../../etc/passwd",
		"/notes/conversations/../../../etc/passwd",
		"/notes/secret.txt",
		"/notes/",
	} {
		res := getNotes(t, s, url)
		// A path that walks out is cleaned by the mux or refused by the
		// sandbox; either way the body must not contain the target file,
		// and the answer must not be a 200.
		if strings.Contains(res.Body.String(), "root:") {
			t.Errorf("%s leaked a file outside the notes root", url)
		}
		if strings.Contains(res.Body.String(), "not markdown") {
			t.Errorf("%s served a non-markdown file", url)
		}
		if res.Code == http.StatusOK {
			t.Errorf("%s answered 200, want an error status", url)
		}
	}
}

// TestNotesMissingRootDegrades: a missing mount must not take the dashboard
// down — the page says so and every other route still works.
func TestNotesMissingRootDegrades(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("NOTES_DIR", filepath.Join(dir, "nope"))
	s := &Server{notes: initNotes()}
	tmpl, err := parseTemplates(t)
	if err != nil {
		t.Fatal(err)
	}
	s.tmpl = tmpl
	res := getNotes(t, s, "/notes")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", res.Code)
	}
	if !strings.Contains(res.Body.String(), "Notes root not readable") {
		t.Error("page did not report the unreadable root")
	}
}

func TestNoteAnchor(t *testing.T) {
	cases := []struct{ in, want string }{
		{"00:55 ELR-80 B3 after Gate A (sonnet)", "00-55-elr-80-b3-after-gate-a-sonnet"},
		{"## Open", "open"},
		{"Keep notes — things done", "keep-notes-things-done"},
		{"  spaced  out  ", "spaced-out"},
		{"!!!", ""},
		{"café iced tea", "caf-iced-tea"},
	}
	for _, c := range cases {
		if got := noteAnchor(c.in); got != c.want {
			t.Errorf("noteAnchor(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRenderNotesMarkdown(t *testing.T) {
	src := "# Title\n\nA paragraph with **bold** and `code`.\n\n" +
		"- one\n- two\n\n1. first\n2. second\n\n" +
		"> quoted\n\n```\nraw <b> & escaped\n```\n\n" +
		"[dashboard](http://111.1.2.27:8080/map) and a bare http://111.1.2.27:8080/map link.\n"
	got := renderNotesMarkdown(src)
	for _, want := range []string{
		"<h1 id=\"title\">Title</h1>",
		"<strong>bold</strong>",
		"<code>code</code>",
		"<ul>\n<li>one</li>\n<li>two</li>\n</ul>",
		"<ol>\n<li>first</li>\n<li>second</li>\n</ol>",
		"<blockquote>quoted</blockquote>",
		"<pre><code>raw &lt;b&gt; &amp; escaped\n</code></pre>",
		`<a href="http://111.1.2.27:8080/map" rel="noopener">dashboard</a>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	// The bare URL is autolinked too, and exactly twice overall (the
	// markdown link's href is not double-wrapped).
	if n := strings.Count(got, "<a href="); n != 2 {
		t.Errorf("want 2 links, got %d in:\n%s", n, got)
	}
}

// TestRenderNotesMarkdownEscapes: a note is agent-written text shown in the
// owner's browser; it must never carry markup of its own.
func TestRenderNotesMarkdownEscapes(t *testing.T) {
	got := renderNotesMarkdown("# <script>alert(1)</script>\n\n<b>raw</b> [x](javascript:alert(1))\n")
	if strings.Contains(got, "<script>") || strings.Contains(got, "<b>") {
		t.Errorf("markup passed through:\n%s", got)
	}
	if strings.Contains(got, `href="javascript:`) {
		t.Errorf("unsafe scheme linked:\n%s", got)
	}
}

// TestRenderNotesMarkdownDuplicateHeadings: a day's notes repeat "## Open",
// so ids have to stay unique or the second anchor never resolves.
func TestRenderNotesMarkdownDuplicateHeadings(t *testing.T) {
	got := renderNotesMarkdown("## Open\n\na\n\n## Open\n\nb\n")
	if !strings.Contains(got, `id="open"`) || !strings.Contains(got, `id="open-2"`) {
		t.Errorf("duplicate headings not disambiguated:\n%s", got)
	}
}
