package boardout

import (
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

// Two comments queued against one outbox directory land as exactly two
// pending writes, each carrying the ref, the model-prefixed HTML and the
// source the CLI writes.
func TestCommentWritesOneOutboxEntry(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_BOARD_OUTBOX", dir)
	t.Setenv("PLANE_PROJECT", "")

	for i, text := range []string{"first note", "second note"} {
		if err := Comment("ELR-69", text, "jarvis-brain"); err != nil {
			t.Fatalf("Comment #%d: %v", i+1, err)
		}
	}

	ob, err := boardoutbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 {
		t.Fatalf("pending = %d writes, want 2: %+v", len(ws), ws)
	}
	want := []string{"first note", "second note"}
	for i, w := range ws {
		if w.Op != boardoutbox.OpComment {
			t.Errorf("write %d op = %q", i, w.Op)
		}
		if w.Item != "ELR-69" {
			t.Errorf("write %d item = %q, want ELR-69", i, w.Item)
		}
		if w.Source != Source {
			t.Errorf("write %d source = %q, want %q", i, w.Source, Source)
		}
		if w.HTML != CommentHTML("jarvis-brain", want[i]) {
			t.Errorf("write %d html = %q, want the %q body", i, w.HTML, want[i])
		}
		if !strings.Contains(w.HTML, "jarvis-brain: "+want[i]) {
			t.Errorf("write %d html = %q, missing the model prefix and text", i, w.HTML)
		}
		if w.Project != "AAB" {
			t.Errorf("write %d project = %q, want the default AAB", i, w.Project)
		}
		if w.ID == "" || w.Created.IsZero() {
			t.Errorf("write %d not stamped by the outbox: %+v", i, w)
		}
	}
	if ws[0].ID == ws[1].ID {
		t.Errorf("both writes share id %q", ws[0].ID)
	}
}

// An explicit project reaches the write; $PLANE_PROJECT is the fallback the
// CLI's --project flag would otherwise have supplied.
func TestCommentProjectResolution(t *testing.T) {
	t.Setenv("JARVIS_BOARD_OUTBOX", t.TempDir())

	t.Setenv("PLANE_PROJECT", "T2I")
	if err := Comment("0f8a2c1e-aaaa-bbbb-cccc-0123456789ab", "env project", "m"); err != nil {
		t.Fatal(err)
	}
	if err := Comment("1f8a2c1e-aaaa-bbbb-cccc-0123456789ab", "flag project", "m", "EVB"); err != nil {
		t.Fatal(err)
	}

	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 2 {
		t.Fatalf("pending = %d writes, want 2", len(ws))
	}
	got := map[string]string{}
	for _, w := range ws {
		got[w.Item] = w.Project
	}
	if got["0f8a2c1e-aaaa-bbbb-cccc-0123456789ab"] != "T2I" {
		t.Errorf("env project = %q, want T2I", got["0f8a2c1e-aaaa-bbbb-cccc-0123456789ab"])
	}
	if got["1f8a2c1e-aaaa-bbbb-cccc-0123456789ab"] != "EVB" {
		t.Errorf("explicit project = %q, want EVB", got["1f8a2c1e-aaaa-bbbb-cccc-0123456789ab"])
	}
}

// An empty comment or ref is refused by the outbox, not queued.
func TestCommentRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JARVIS_BOARD_OUTBOX", dir)

	for _, blank := range []string{"", "   ", "\n"} {
		if err := Comment("ELR-69", blank, "m"); err == nil {
			t.Errorf("blank comment %q queued", blank)
		}
	}
	if err := Comment("", "text", "m"); err == nil {
		t.Error("empty ref queued")
	}
	ob, err := boardoutbox.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := ob.Pending()
	if err != nil {
		t.Fatal(err)
	}
	if len(ws) != 0 {
		t.Fatalf("pending = %+v, want none", ws)
	}
}

func TestCommentHTMLEscapesAndBreaks(t *testing.T) {
	got := CommentHTML("m", " a <b> & \"c\"\nd ")
	want := "<p>m: a &lt;b&gt; &amp; &#34;c&#34;<br>d</p>"
	if got != want {
		t.Errorf("CommentHTML = %q, want %q", got, want)
	}
}
