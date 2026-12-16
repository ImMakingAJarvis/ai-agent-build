// Package boardout is the one writer of a board comment. `jarvis-board
// comment` and the MCP board_comment tool both call Comment, so a comment
// queued from a round and one queued from the CLI cannot drift in shape:
// same outbox directory, same file, same fields, same model prefix.
//
// The entry itself is a boardoutbox.Write; plane-bridge's syncer drains the
// outbox and posts it. This package only decides what a comment write looks
// like and appends it — it never calls Plane.
package boardout

import (
	"errors"
	"html"
	"os"
	"strings"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
)

// Source is the outbox Source field: comments queued through this package
// came from the board CLI or the MCP tool, both of which act for the agent.
const Source = "jarvis-board"

// Comment appends a model-prefixed comment on the board item ref to the
// board outbox, which is where `jarvis-board comment <ref> <text>` writes
// today: OpComment, the text wrapped by CommentHTML, Source "jarvis-board",
// the item as typed, and the directory from boardoutbox.Dir()
// ($JARVIS_BOARD_OUTBOX, else <data dir>/board-outbox).
//
// ref is a Plane display id (T2I-3), a UUID or a bare sequence. project is
// read only for the latter two (a display id names its own project) and
// defaults to $PLANE_PROJECT, then "AAB" — the CLI's --project chain, so
// the optional argument only exists to carry that flag. model prefixes the
// comment text.
func Comment(ref, text, model string, project ...string) error {
	// The CLI's "empty comment" guard, kept here so a caller that passes a
	// blank message (the MCP tool, a template with no body) cannot queue an
	// empty <p> on the card.
	if strings.TrimSpace(text) == "" {
		return errors.New("boardout: empty comment")
	}
	w := boardoutbox.Write{
		Op:      boardoutbox.OpComment,
		Item:    ref,
		Project: firstProject(project),
		HTML:    CommentHTML(model, text),
		Source:  Source,
	}
	// Enqueue validates w (empty ref, empty comment) and stamps its id.
	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		return err
	}
	_, err = ob.Enqueue(w)
	return err
}

// CommentHTML renders the comment body the board convention uses: one
// <p>, HTML-escaped, newlines as <br> so a multi-line message keeps its
// shape, and the model name as the prefix ("<model>: <text>").
func CommentHTML(model, msg string) string {
	escaped := html.EscapeString(model + ": " + strings.TrimSpace(msg))
	return "<p>" + strings.ReplaceAll(escaped, "\n", "<br>") + "</p>"
}

// firstProject returns the caller's project when one was given, else the
// environment's default chain.
func firstProject(project []string) string {
	if len(project) > 0 && strings.TrimSpace(project[0]) != "" {
		return strings.TrimSpace(project[0])
	}
	if p := strings.TrimSpace(os.Getenv("PLANE_PROJECT")); p != "" {
		return p
	}
	return "AAB"
}
