// jarvis-board is the CLI for the agent's identity on the Plane board
// (P6 of docs/work-board/PLAN.md): every item the agent touches gets a
// model-prefixed comment, and status messages carry the board link.
//
//	jarvis-board link <item>                print the browser URL for an item
//	jarvis-board item <item>                one line: AAB-4 [state] title link
//	jarvis-board comment <item> [msg...]    post "<model>: <msg>" (stdin if no msg)
//	jarvis-board state <item> <state> [msg] move the item to <state> (by name,
//	                                        case-insensitive); with a msg, also
//	                                        post "<model>: <msg>"
//	jarvis-board assign <item> <email>  set the assignee to that workspace member
//	jarvis-board describe <item>        replace the description with stdin (plain text)
//	jarvis-board outbox [requeue|drain] show queued/dead board writes; requeue
//	                                    the dead; drain once (if the bridge is not)
//
// Plane is a view and assignment UI, not the source of truth (ELR-69), so
// comment, state and done do not call Plane: they append the write to the
// local board outbox (internal/boardoutbox) and exit 0 at once; the
// syncer in plane-bridge delivers it, in order per item, riding out 429s.
// --sync keeps the old blocking call for callers that need Plane's answer.
// Reads (item, link) and the rare assign/describe stay direct, with a
// short timeout and no 429 retry loop, so they can never hang a round.
//
// <item> is a work-item reference: a UUID, a display id like "AAB-43",
// or a bare sequence "43". A prefixed display id selects its project by
// identifier prefix, so "T2I-3" works with no --project flag.
//
// Flags:
//
//	--project <ref>   project for UUID and bare-sequence refs
//	                  (default $PLANE_PROJECT, "AAB")
//	--model <name>    model name for the comment prefix (default $JARVIS_MODEL,
//	                  "jarvis-brain")
//	--sync            comment/state/done: call Plane now and wait for the
//	                  result instead of queueing (also JARVIS_BOARD_SYNC=1)
//
// Config comes from the PLANE_* environment, falling back to the daemon env
// file (~/.config/jarvis/agent.env) via plane.FromEnv.
package main

import (
	"context"
	"flag"
	"fmt"
	"html"
	"io"
	"os"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardout"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/planeepic"
)

const usage = `usage (flags go before the positional args):
  jarvis-board link <item>
  jarvis-board item <item>
  jarvis-board comment <item> [message...]
  jarvis-board state <item> <state> [message...]
  jarvis-board done <item> [message...]
  jarvis-board assign <item> <email>
  jarvis-board describe <item>          description is plain text on stdin
  jarvis-board outbox [requeue|drain]

  "state" moves the item to <state> (matched by name, case-insensitive);
  "done" is a shortcut for state <item> Done. With a trailing message the
  command also posts it as a model-prefixed comment.
  "assign" sets the single assignee to the workspace member with that email
  and adds them to the project as an editor if they are not already a member.
  "describe" replaces the description with stdin, escaped as HTML.

  comment, state and done queue the write in the local board outbox and
  return at once; plane-bridge delivers it (ELR-69). "outbox" lists what is
  queued or dead-lettered; "outbox requeue" retries the dead ones;
  "outbox drain" sends the queue once (refused while plane-bridge drains).

flags:
  --project <ref>   project ref (default $PLANE_PROJECT or "AAB")
  --model <name>    model name for the comment prefix
                    (default $JARVIS_MODEL or "jarvis-brain")
  --sync            comment/state/done: call Plane now and wait (old
                    behaviour; also JARVIS_BOARD_SYNC=1)

<item> is a UUID or a display id like AAB-43`

// opts is the resolved command-line configuration.
type opts struct {
	project string
	model   string
	sync    bool
}

// Timeouts for the calls that still go to Plane directly. Each HTTP call
// also stops at the first 429 (MaxRateAttempts 1) instead of sleeping in
// the client, so a rate-limited Plane fails the command fast.
const (
	readTimeout  = 20 * time.Second
	writeTimeout = 45 * time.Second
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "outbox" {
		outboxCmd(os.Args[2:])
		return
	}
	if len(os.Args) < 3 {
		fail(usage)
	}
	o := &opts{}
	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	fs.StringVar(&o.project, "project", "", "project ref")
	fs.StringVar(&o.model, "model", "", "model name for the comment prefix")
	fs.BoolVar(&o.sync, "sync", false, "call Plane now instead of queueing")
	fs.Parse(os.Args[2:])
	args := fs.Args()
	if len(args) < 1 {
		fail(usage)
	}
	// Go's flag package stops at the first positional, so a flag typed after
	// the subcommand's args would silently land in the comment text. Fail
	// loudly instead of posting it.
	for _, a := range args {
		if a == "-model" || a == "--model" || a == "-project" || a == "--project" || a == "-sync" || a == "--sync" {
			fail(`flags must come before the positional args, e.g.
  jarvis-board comment --model jarvis-brain AAB-4 <message>`)
		}
	}

	o.project = firstNonEmpty(o.project, os.Getenv("PLANE_PROJECT"), "AAB")
	o.model = firstNonEmpty(o.model, os.Getenv("JARVIS_MODEL"), "jarvis-brain")
	if v := os.Getenv("JARVIS_BOARD_SYNC"); v == "1" || strings.EqualFold(v, "true") {
		o.sync = true
	}

	cmd := os.Args[1]
	// Board writes go to the outbox: no Plane call, no wait.
	if !o.sync {
		switch cmd {
		case "comment", "state", "done":
			queueWrites(cmd, o, args)
			return
		}
	}
	// link needs no lookup for a prefixed display id.
	if cmd == "link" && isDisplayID(args[0]) {
		if u := plane.BrowseURL(args[0]); u != "" {
			fmt.Println(u)
			return
		}
	}

	c, err := clientFromEnv()
	if err != nil {
		fail(err.Error())
	}
	timeout := readTimeout
	if cmd != "link" && cmd != "item" {
		timeout = writeTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	// A prefixed display id (T2I-3) selects its project by identifier;
	// UUIDs and bare sequences fall back to --project.
	p, itemRef, err := plane.ResolveItemRef(ctx, c, o.project, args[0])
	if err != nil {
		fail(err.Error())
	}
	wi, err := plane.WorkItemByRef(ctx, c, p.ID, itemRef)
	if err != nil {
		fail(err.Error())
	}
	link := c.ItemLink(p, wi)
	ref := fmt.Sprintf("%s-%d", p.Identifier, wi.SequenceID)

	switch cmd {
	case "link":
		fmt.Println(link)

	case "item":
		state, err := stateName(ctx, c, p.ID, wi.State)
		if err != nil {
			fail(err.Error())
		}
		fmt.Printf("%s [%s] %s %s\n", ref, state, wi.Name, link)

	case "comment":
		msg := message(args[1:])
		if msg == "" {
			fail("empty comment")
		}
		cm, err := c.AddComment(ctx, p.ID, wi.ID, boardout.CommentHTML(o.model, msg))
		if err != nil {
			fail(err.Error())
		}
		fmt.Printf("%s commented: %s\n", cm.ID, link)

	case "state":
		if len(args) < 2 {
			fail(usage)
		}
		moveState(ctx, c, p, wi, ref, link, args[1], o.model, args[2:])

	case "assign":
		if len(args) < 2 {
			fail(usage)
		}
		assignItem(ctx, c, p, wi, ref, link, args[1])

	case "describe":
		body, err := io.ReadAll(os.Stdin)
		if err != nil {
			fail(err.Error())
		}
		text := strings.TrimSpace(string(body))
		if text == "" {
			fail("empty description")
		}
		htmlBody := "<p>" + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>"
		if _, err := c.SetDescriptionHTML(ctx, p.ID, wi.ID, htmlBody); err != nil {
			fail(err.Error())
		}
		fmt.Printf("%s description set %s\n", ref, link)

	case "done":
		// The common completion case, spelled out for the worker.
		moveState(ctx, c, p, wi, ref, link, "Done", o.model, args[1:])

	default:
		fail(usage)
	}
}

// clientFromEnv is plane.FromEnv with the 429 retry loop off: a direct
// call that hits the rate limit fails at once with the error instead of
// sleeping 30 s per attempt inside a round.
func clientFromEnv() (*plane.Client, error) {
	ws := plane.EnvValue("PLANE_WORKSPACE")
	if ws == "" {
		ws = "jarvis"
	}
	return plane.New(plane.Config{
		BaseURL:         plane.EnvValue("PLANE_URL"),
		APIKey:          plane.EnvValue("PLANE_API_KEY"),
		Workspace:       ws,
		Email:           plane.EnvValue("PLANE_BOT_EMAIL"),
		Password:        plane.EnvValue("PLANE_BOT_PASSWORD"),
		MaxRateAttempts: 1,
	})
}

// isDisplayID reports whether ref is a prefixed display id like ELR-69.
func isDisplayID(ref string) bool {
	prefix, seq, ok := strings.Cut(ref, "-")
	if !ok || prefix == "" || seq == "" {
		return false
	}
	for _, r := range seq {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// buildWrites turns state/done into outbox writes. done (and state with a
// message) is a state move then a comment, in that order. A bare comment is
// not built here: it goes through boardout.Comment so the CLI and the MCP
// board_comment tool queue the same write (internal/boardout).
func buildWrites(cmd string, o *opts, args []string, msgOf func([]string) string) ([]boardoutbox.Write, error) {
	item := args[0]
	base := boardoutbox.Write{Item: item, Project: o.project, Source: boardout.Source}
	var ws []boardoutbox.Write
	var msgArgs []string
	switch cmd {
	case "state":
		if len(args) < 2 {
			return nil, fmt.Errorf("%s", usage)
		}
		w := base
		w.Op, w.State = boardoutbox.OpState, args[1]
		ws, msgArgs = append(ws, w), args[2:]
	case "done":
		w := base
		w.Op, w.State = boardoutbox.OpState, "Done"
		ws, msgArgs = append(ws, w), args[1:]
	}
	if msg := msgOf(msgArgs); msg != "" {
		w := base
		w.Op, w.HTML = boardoutbox.OpComment, boardout.CommentHTML(o.model, msg)
		ws = append(ws, w)
	}
	return ws, nil
}

// queueWrites appends the command's writes to the outbox and returns.
func queueWrites(cmd string, o *opts, args []string) {
	if cmd == "comment" {
		msg := message(args[1:])
		if msg == "" {
			fail("empty comment")
		}
		if err := boardout.Comment(args[0], msg, o.model, o.project); err != nil {
			fail(err.Error() + " (use --sync to call Plane directly)")
		}
		fmt.Println(queuedLine(args[0], "comment", ""))
		return
	}
	ws, err := buildWrites(cmd, o, args, message)
	if err != nil {
		fail(err.Error())
	}
	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		fail(err.Error() + " (use --sync to call Plane directly)")
	}
	for _, w := range ws {
		w, err := ob.Enqueue(w)
		if err != nil {
			fail(err.Error() + " (use --sync to call Plane directly)")
		}
		what := "comment"
		if w.Op == boardoutbox.OpState {
			what = "-> " + w.State
		}
		fmt.Println(queuedLine(w.Item, what, w.ID))
	}
}

// queuedLine is the confirmation a queued write prints: the ref, what was
// queued, the outbox id when the caller has one, and the item's board link.
func queuedLine(item, what, id string) string {
	line := fmt.Sprintf("%s %s queued", strings.ToUpper(item), what)
	if id != "" {
		line += " (" + id + ")"
	}
	if isDisplayID(item) {
		if u := plane.BrowseURL(item); u != "" {
			line += " " + u
		}
	}
	return line
}

// outboxCmd shows the outbox, or requeues its dead letters.
func outboxCmd(args []string) {
	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		fail(err.Error())
	}
	if len(args) > 0 && args[0] == "drain" {
		drainOnce(ob)
		return
	}
	if len(args) > 0 {
		if args[0] != "requeue" {
			fail(usage)
		}
		n, err := ob.Requeue()
		if err != nil {
			fail(err.Error())
		}
		fmt.Printf("requeued %d dead write(s)\n", n)
		return
	}
	pending, err := ob.Pending()
	if err != nil {
		fail(err.Error())
	}
	dead, err := ob.Dead()
	if err != nil {
		fail(err.Error())
	}
	fmt.Printf("outbox %s: %d pending, %d dead\n", ob.Path(), len(pending), len(dead))
	show := func(tag string, ws []boardoutbox.Write) {
		for _, w := range ws {
			what := w.Op
			if w.Op == boardoutbox.OpState {
				what = "state -> " + w.State
			}
			line := fmt.Sprintf("%s %s %s %s (queued %s", tag, w.ID, strings.ToUpper(w.Item), what, w.Created.Format(time.RFC3339))
			if w.Attempts > 0 {
				line += fmt.Sprintf(", %d attempts", w.Attempts)
			}
			line += ")"
			if w.LastError != "" {
				line += "\n    " + w.LastError
			}
			fmt.Println(line)
		}
	}
	show("pending", pending)
	show("dead", dead)
}

// drainOnce runs one syncer pass from the CLI — for when plane-bridge is
// down or not yet running the syncer. It takes the same lock as the
// bridge's syncer, so it refuses to run alongside it.
func drainOnce(ob *boardoutbox.Outbox) {
	unlock, err := ob.LockSyncer()
	if err != nil {
		fail(err.Error())
	}
	defer unlock()
	c, err := clientFromEnv()
	if err != nil {
		fail(err.Error())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s := &boardoutbox.Syncer{Outbox: ob, Client: c}
	res, err := s.Drain(ctx)
	if err != nil {
		fail(err.Error())
	}
	fmt.Printf("sent %d, dead %d, failed %d, coalesced %d\n", res.Sent, res.Dead, res.Failed, res.Coalesced)
	if res.RateLimited > 0 {
		fmt.Printf("Plane rate-limited: retry in %s\n", res.RateLimited)
	}
}

// moveState moves the item to the named state (case-insensitive) and, when
// a message is given, posts it as a model-prefixed comment — one command
// covers "the worker is done with this task, update the Plane item".
func moveState(ctx context.Context, c *plane.Client, p *plane.Project, wi *plane.WorkItem, ref, link, stateName, model string, msgArgs []string) {
	st, err := c.StateByName(ctx, p.ID, stateName)
	if err != nil {
		fail(err.Error())
	}
	if _, err := c.SetState(ctx, p.ID, wi.ID, st.ID); err != nil {
		fail(err.Error())
	}
	if msg := message(msgArgs); msg != "" {
		if _, err := c.AddComment(ctx, p.ID, wi.ID, boardout.CommentHTML(model, msg)); err != nil {
			fail(err.Error())
		}
	}
	fmt.Printf("%s -> %s %s\n", ref, st.Name, link)
}

// assignItem sets the card's only assignee to the workspace member with
// email, adding them to the project as an editor when they are not already
// a member (a viewer cannot be assigned work on this Plane build).
func assignItem(ctx context.Context, c *plane.Client, p *plane.Project, wi *plane.WorkItem, ref, link, email string) {
	email = strings.TrimSpace(email)
	members, err := c.ListWorkspaceMembers(ctx)
	if err != nil {
		fail(err.Error())
	}
	var userID string
	for _, m := range members {
		if strings.EqualFold(m.Email, email) {
			userID = m.ID
			break
		}
	}
	if userID == "" {
		fail("no workspace member " + email)
	}
	projMembers, err := c.ListProjectMembers(ctx, p.ID)
	if err != nil {
		fail(err.Error())
	}
	inProject := false
	for _, m := range projMembers {
		if m.ID == userID {
			inProject = true
			break
		}
	}
	if !inProject {
		if err := c.AddProjectMember(ctx, p.ID, userID, planeepic.EditorRole); err != nil {
			fail(err.Error())
		}
	}
	if _, err := c.SetAssignees(ctx, p.ID, wi.ID, []string{userID}); err != nil {
		fail(err.Error())
	}
	fmt.Printf("%s assigned %s %s\n", ref, email, link)
}

// stateName resolves a state id to its name ("" when unknown).
func stateName(ctx context.Context, c *plane.Client, projectID, stateID string) (string, error) {
	if stateID == "" {
		return "", nil
	}
	states, err := c.ListStates(ctx, projectID)
	if err != nil {
		return "", err
	}
	for i := range states {
		if states[i].ID == stateID {
			return states[i].Name, nil
		}
	}
	return "unknown", nil
}

// firstNonEmpty returns the first non-empty argument.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// message joins args, or reads stdin when there are none.
func message(args []string) string {
	if len(args) > 0 {
		return strings.Join(args, " ")
	}
	b, err := io.ReadAll(os.Stdin)
	if err != nil {
		fail(err.Error())
	}
	return strings.TrimSpace(string(b))
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "jarvis-board:", msg)
	os.Exit(1)
}
