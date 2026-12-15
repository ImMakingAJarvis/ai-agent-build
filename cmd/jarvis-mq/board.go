// board.go — `jarvis-mq board <subcommand>`: the model-facing CLI for the
// message board (plan-plugins part 1, task plg-board-commands).
//
// RabbitMQ is the channel: `post`, `claim` and `release` publish a
// queue.Event on the events exchange with routing key
// board.<channel>.<kind>; the message-board plugin is the only writer of
// the log and appends each post to the Redis stream + the JSONL record.
// Redis is the read model (internal/msgboard: streams, cursors, presence,
// claims), which the CLI reads and writes directly because claims are
// synchronous — the claimer needs the answer now.
//
// Addressing is by job id, not by identity: the job id comes from --job
// or $JARVIS_JOB_ID, the identity from agentjob.MailboxIdentityFor the
// round's driver, and repo-relative paths from `git rev-parse
// --show-toplevel`.
//
// Every subcommand is gated on plugins.message-board.enabled: when the
// plugin is off, the command prints one line and exits 0; `brief` and
// `hook` stay completely silent. The hook fails open: any error, a
// missing Redis or a switched-off plugin prints nothing and exits 0 — a
// broken board never breaks a round.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/redis/go-redis/v9"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/errq"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugin"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plugins/messageboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
)

const (
	// boardOffMessage is the one line every gated subcommand prints when
	// plugins.message-board.enabled is off (brief and hook print nothing).
	boardOffMessage = "message-board plugin is off — enable it on the dashboard's /settings page; nothing to do."

	// boardHookMaxBytes caps the additionalContext the PreToolUse hook
	// injects, so one flood of posts cannot blow the round's context.
	boardHookMaxBytes = 4096

	// boardStopScan is how many posts the Stop hook scans per channel for
	// unanswered questions (the stream is capped at 1000 anyway).
	boardStopScan = 1000
)

// boardPostKinds are the post kinds the plan defines; `post` defaults to
// the plain note kind.
var boardPostKinds = map[string]bool{
	"post": true, "question": true, "answer": true, "result": true,
}

// boardPublisher publishes one board event. The production implementation
// wraps queue.EventPublisher; the test fake records events instead.
type boardPublisher interface {
	PublishBoardEvent(ctx context.Context, e queue.Event) error
}

type eventPublisherAdapter struct{ p *queue.EventPublisher }

func (a eventPublisherAdapter) PublishBoardEvent(ctx context.Context, e queue.Event) error {
	return a.p.Publish(ctx, e)
}

// boardEnv is everything a board subcommand works with. Tests build one
// directly (miniredis + a fake publisher); production code builds it from
// boardOpts.env.
type boardEnv struct {
	board    *msgboard.Board
	pub      boardPublisher
	settings settings.Settings
	out      io.Writer

	jobID    string
	identity string
	model    string
	driver   string
	repo     string // git toplevel of the cwd, "" outside a repo

	chans       []string // the job's channels; resolved lazily by Channels()
	chansSet    bool
	claimIgnore []string
}

// boardOpts are the flags every board subcommand carries.
type boardOpts struct {
	jobID   string
	channel string
	driver  string
}

func addBoardFlags(fs *flag.FlagSet) *boardOpts {
	o := &boardOpts{}
	fs.StringVar(&o.jobID, "job", "", "job id (default $JARVIS_JOB_ID)")
	fs.StringVar(&o.channel, "channel", "", "channel override (default: the job's task channel)")
	fs.StringVar(&o.driver, "driver", "", "round driver (default: looked up from the job store)")
	return o
}

// env wires the production environment: Redis (the read model), the
// events publisher, the job's identity and channels.
func (o *boardOpts) env(cfg settings.Settings) (*boardEnv, error) {
	jobID := o.jobID
	if jobID == "" {
		jobID = os.Getenv("JARVIS_JOB_ID")
	}
	if jobID == "" {
		return nil, errors.New("board: no job id (--job or $JARVIS_JOB_ID)")
	}
	e := &boardEnv{out: os.Stdout, settings: cfg, jobID: jobID}

	addr := agentjob.StreamAddr()
	if addr == "off" || addr == "none" {
		return nil, errors.New("board: Redis is disabled here (JARVIS_REDIS=off)")
	}
	opt, err := redis.ParseURL(addr)
	if err != nil {
		return nil, fmt.Errorf("board: bad JARVIS_REDIS %q: %w", addr, err)
	}
	rdb := redis.NewClient(opt)
	e.board = msgboard.New(rdb, agentjob.DataDir())

	conn, err := newConn()
	if err != nil {
		rdb.Close()
		return nil, err
	}
	p, err := queue.NewEventPublisher(conn, "jarvis-mq")
	if err != nil {
		conn.Close()
		rdb.Close()
		return nil, err
	}
	e.pub = eventPublisherAdapter{p: p}

	driver := o.driver
	var job agentjob.Job
	if st, err := agentjob.Open(agentjob.DataDir()); err == nil {
		if j, jerr := st.Get(jobID); jerr == nil {
			job = j
			if driver == "" {
				driver = j.Driver
			}
		}
	}
	if driver == "" {
		driver = "local"
	}
	e.driver = driver
	e.identity = agentjob.MailboxIdentityFor(driver)
	e.model = os.Getenv("JARVIS_MODEL")
	if e.model == "" {
		e.model = agentjob.ModelFor(driver)
	}
	e.repo = boardGitToplevel()
	e.claimIgnore = boardStringValues(cfg, "claim_ignore", []string{"notes/"})
	if o.channel != "" {
		e.chans = []string{o.channel}
	} else {
		// Always the job's own task channel; plus the epic channel when the
		// job is in an epic and the group is not a solo group (the plugin's
		// channelsFor rule).
		e.chans = []string{"task-" + boardNormalizeChannel(jobID)}
		if job.ID != "" {
			if group := job.Group(); job.Epic != "" || group != jobID {
				if !boardHasString(boardStringValues(cfg, "solo_groups", []string{"chat"}), group) {
					e.chans = append(e.chans, "epic-"+boardNormalizeChannel(group))
				}
			}
		}
	}
	e.chansSet = true
	return e, nil
}

// hookBoardEnv builds the environment for `board hook` without ever
// failing: a missing job id, a dead Redis or a dead broker all yield an
// env the hook itself turns into silence (fail open).
func hookBoardEnv(cfg settings.Settings) *boardEnv {
	jobID := os.Getenv("JARVIS_JOB_ID")
	if jobID == "" {
		return nil
	}
	o := &boardOpts{jobID: jobID}
	e, err := o.env(cfg)
	if err != nil {
		// A partial env: runBoardHook guards on board/identity being nil.
		return &boardEnv{settings: cfg, jobID: jobID}
	}
	return e
}

// Channels lists the job's channels: always its own task channel, plus
// the epic channel when the job is in an epic and the group is not a solo
// group. The --channel override replaces the whole list.
func (e *boardEnv) Channels() []string {
	if e.chansSet {
		return e.chans
	}
	e.chansSet = true
	if e.chans == nil {
		e.chans = []string{"task-" + boardNormalizeChannel(e.jobID)}
	}
	return e.chans
}

// channel picks the channel a command works on: the --channel override,
// else the job's first channel.
func (e *boardEnv) channel(override string) string {
	if override != "" {
		return override
	}
	chs := e.Channels()
	if len(chs) == 0 {
		return ""
	}
	return chs[0]
}

var boardBadChannelRe = regexp.MustCompile(`[^a-z0-9-]+`)

// boardNormalizeChannel makes s safe as a channel name (a routing-key
// segment): lowercase, every other rune becomes "-", trimmed. Same rule
// the message-board plugin applies.
func boardNormalizeChannel(s string) string {
	return strings.Trim(boardBadChannelRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// boardGitToplevel returns the repository root of the cwd, or "" when the
// cwd is not in a git repository.
func boardGitToplevel() string {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// repoRel turns a tool-input path into a repo-relative slash path. Paths
// outside the repository resolve to "" (never claimed).
func (e *boardEnv) repoRel(p string) string {
	p = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(p), "./"))
	if p == "" {
		return ""
	}
	if e.repo != "" && filepath.IsAbs(p) {
		rel, err := filepath.Rel(e.repo, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return ""
		}
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(p)
}

// claimIgnored reports whether rel is under a never-claim prefix (notes/
// by default — the shared append-only notes are claimed by nobody).
func (e *boardEnv) claimIgnored(rel string) bool {
	for _, pre := range e.claimIgnore {
		if pre != "" && strings.HasPrefix(rel, pre) {
			return true
		}
	}
	return false
}

func boardHasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// boardStringValues reads one string-list value of the message-board
// plugin's stored settings, falling back to def when unset.
func boardStringValues(cfg settings.Settings, key string, def []string) []string {
	pc, ok := cfg.Plugins[messageboard.ID]
	if !ok {
		return def
	}
	raw, ok := pc.Values[key]
	if !ok {
		return def
	}
	switch v := raw.(type) {
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	case string:
		return []string{v}
	}
	return def
}

// boardPluginEnabled resolves the plugin's switch: the stored value when
// Nathan has set it, otherwise the manifest's DefaultEnabled (false).
func boardPluginEnabled(cfg settings.Settings) bool {
	var stored *bool
	if pc, ok := cfg.Plugins[messageboard.ID]; ok {
		stored = pc.Enabled
	}
	return plugin.Enabled(messageboard.New().Manifest(), stored)
}

// boardNewID is the post id generator (same shape as the msgboard store's).
func boardNewID() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("board: id: %w", err)
	}
	return "p" + hex.EncodeToString(b[:]), nil
}

// ---------------------------------------------------------------- runBoard

func runBoard(args []string) error {
	return runBoardCfg(args, errq.LoadSettings(), os.Stdout)
}

// runBoardCfg is runBoard with the settings and the output writer injected
// (the tests gate on a disabled settings document without a live stack).
func runBoardCfg(args []string, cfg settings.Settings, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: jarvis-mq board <post|read|unread|who|join|leave|brief|hook|check|claim|release|check-staged> [flags]")
	}
	cmd, rest := args[0], args[1:]

	// The gate: every subcommand needs plugins.message-board.enabled on.
	// brief and hook stay silent when it is off; everything else says why
	// it did nothing and exits 0.
	if !boardPluginEnabled(cfg) {
		if cmd == "brief" || cmd == "hook" {
			return nil
		}
		fmt.Fprintln(out, boardOffMessage)
		return nil
	}

	if cmd == "hook" {
		// The hook controls its own exit code (2 blocks a Stop) and fails
		// open, so it never goes through the error path below.
		code := runBoardHook(os.Stdin, out, os.Stderr, hookBoardEnv(cfg))
		if code != 0 {
			os.Exit(code)
		}
		return nil
	}

	fs := flag.NewFlagSet("board "+cmd, flag.ExitOnError)
	o := addBoardFlags(fs)
	switch cmd {
	case "post":
		kind := fs.String("kind", "post", "post kind: post, question, answer or result")
		to := fs.String("to", "", "addressee: a job id, an identity or all")
		replyTo := fs.String("reply-to", "", "the post id this answers")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardPost(e, e.channel(o.channel), *kind, *to, *replyTo, strings.Join(fs.Args(), " "))
	case "read":
		limit := fs.Int("limit", 50, "max posts to show")
		after := fs.String("after", "", "stream id to read after (cursor)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardRead(e, e.channel(o.channel), *after, *limit)
	case "unread":
		noAdvance := fs.Bool("no-advance", false, "print the unread posts without moving the cursor")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardUnread(e, *noAdvance)
	case "who":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardWho(e)
	case "join", "leave":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		if fs.NArg() == 0 {
			return fmt.Errorf("board %s wants at least one channel name", cmd)
		}
		return boardMembership(e, cmd == "join", fs.Args())
	case "brief":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardBrief(e)
	case "check":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardCheck(e, fs.Args())
	case "claim":
		reason := fs.String("reason", "", "what the claim is for (goes on the board)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardClaim(e, *reason, fs.Args())
	case "release":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardRelease(e)
	case "check-staged":
		if err := fs.Parse(rest); err != nil {
			return err
		}
		e, err := o.env(cfg)
		if err != nil {
			return err
		}
		return boardCheckStaged(e)
	default:
		return fmt.Errorf("unknown board subcommand %q (want post, read, unread, who, join, leave, brief, hook, check, claim, release or check-staged)", cmd)
	}
}

// boardPost publishes one post to the channel. The message-board plugin
// is the only writer of the log: this publishes board.<channel>.<kind> on
// the events exchange with publisher semantics that fail loudly when the
// broker is down (Publish returns the channel error).
func boardPost(e *boardEnv, channel, kind, to, replyTo, text string) error {
	if !boardPostKinds[kind] {
		return fmt.Errorf("board: unknown post kind %q (want post, question, answer or result)", kind)
	}
	if strings.TrimSpace(text) == "" {
		return errors.New("board: post needs text")
	}
	id, err := boardNewID()
	if err != nil {
		return err
	}
	// A question carries its addressee in the persisted Job field — the
	// read model keeps no `to` field, and the Stop hook finds questions
	// addressed to this job (or to all) by it. Anything else records the
	// posting job.
	jobField := e.jobID
	if kind == "question" && to != "" {
		jobField = to
	}
	data := map[string]any{
		"id":    id,
		"from":  e.identity,
		"job":   jobField,
		"model": e.model,
		"text":  text,
		"repo":  e.repo,
	}
	if to != "" {
		data["to"] = to
	}
	if replyTo != "" {
		data["reply_to"] = replyTo
	}
	if err := e.publishBoard(channel, kind, data); err != nil {
		return err
	}
	fmt.Fprintf(e.out, "posted %s to %s (%s)\n", id, channel, kind)
	return nil
}

func (e *boardEnv) publishBoard(channel, kind string, data map[string]any) error {
	ev := queue.Event{
		Kind:    queue.BoardKind,
		Subject: channel,
		State:   kind,
		JobID:   e.jobID,
		Source:  e.identity,
		At:      time.Now().UTC(),
		Data:    data,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return e.pub.PublishBoardEvent(ctx, ev)
}

// boardRead prints up to limit posts of one channel after the cursor and
// the next cursor.
func boardRead(e *boardEnv, channel, after string, limit int) error {
	if channel == "" {
		return errors.New("board: no channel (--channel or a job id)")
	}
	posts, cursor, err := e.board.Read(channel, after, limit)
	if err != nil {
		return err
	}
	for _, p := range posts {
		fmt.Fprintf(e.out, "%s %s (%s): %s\n", p.TS, p.From, p.Kind, p.Text)
	}
	fmt.Fprintf(e.out, "cursor: %s\n", cursor)
	return nil
}

// boardUnread prints the posts each of the job's channels has received
// since the job's cursor (its own posts left out) and advances the
// cursor. Nothing is printed when there is nothing unread.
func boardUnread(e *boardEnv, noAdvance bool) error {
	for _, ch := range e.Channels() {
		posts, cursor, err := boardUnreadChannel(e, ch)
		if err != nil {
			return err
		}
		for _, p := range posts {
			fmt.Fprintf(e.out, "%s [%s] %s (%s): %s\n", p.TS, ch, p.From, p.Kind, p.Text)
		}
		if !noAdvance && (cursor != "" || len(posts) > 0) {
			if err := e.board.SetCursor(e.jobID, ch, cursor); err != nil {
				return err
			}
		}
	}
	return nil
}

// boardUnreadChannel reads one channel's posts since the job's cursor,
// dropping the job's own posts. It does not move the cursor.
func boardUnreadChannel(e *boardEnv, ch string) ([]msgboard.Post, string, error) {
	after, err := e.board.GetCursor(e.jobID, ch)
	if err != nil {
		return nil, "", err
	}
	posts, cursor, err := e.board.Read(ch, after, 0)
	if err != nil {
		return nil, "", err
	}
	out := make([]msgboard.Post, 0, len(posts))
	for _, p := range posts {
		if p.From == e.identity {
			continue
		}
		out = append(out, p)
	}
	return out, cursor, nil
}

// boardWho prints the jobs seen on the channel in the presence window.
func boardWho(e *boardEnv) error {
	ch := e.Channels()[0]
	if len(e.Channels()) == 0 {
		return errors.New("board: no channel")
	}
	ids, err := e.board.Who(ch)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		fmt.Fprintf(e.out, "nobody seen on %s in the last 30s\n", ch)
		return nil
	}
	for _, id := range ids {
		fmt.Fprintf(e.out, "%s\n", id)
	}
	return nil
}

// boardMembership joins or leaves the named channels for this job.
func boardMembership(e *boardEnv, join bool, channels []string) error {
	for _, ch := range channels {
		ch = boardNormalizeChannel(ch)
		if ch == "" {
			return fmt.Errorf("board: channel name %q normalizes to nothing", ch)
		}
		if join {
			if err := e.board.Join(ch, e.jobID); err != nil {
				return err
			}
			if err := e.board.Touch(ch, e.jobID); err != nil {
				return err
			}
			fmt.Fprintf(e.out, "joined %s\n", ch)
			continue
		}
		if err := e.board.Leave(ch, e.jobID); err != nil {
			return err
		}
		fmt.Fprintf(e.out, "left %s\n", ch)
	}
	return nil
}

// boardBrief prints the BOARD section for the round prompt: the job's
// channels with their recent posts, who is here, and the four lines on
// how to post, ask, answer and claim. It prints nothing when the board is
// empty — a round with no board history gets no board section.
func boardBrief(e *boardEnv) error {
	var sb strings.Builder
	any := false
	for _, ch := range e.Channels() {
		// The recent tail: read the whole (capped) stream and keep the
		// last few posts.
		all, _, err := e.board.Read(ch, "", boardStopScan)
		if err != nil {
			return err
		}
		who, err := e.board.Who(ch)
		if err != nil {
			return err
		}
		if len(all) == 0 && len(who) == 0 {
			continue
		}
		any = true
		fmt.Fprintf(&sb, "channel %s:\n", ch)
		if len(who) > 0 {
			fmt.Fprintf(&sb, "  here: %s\n", strings.Join(who, ", "))
		}
		tail := all
		if len(tail) > 5 {
			tail = tail[len(tail)-5:]
		}
		for _, p := range tail {
			fmt.Fprintf(&sb, "  %s %s (%s): %s\n", p.TS, p.From, p.Kind, oneLine(p.Text))
		}
	}
	if !any {
		return nil
	}
	sb.WriteString("post:   jarvis-mq board post \"text\" [--kind post|question|answer|result]\n")
	sb.WriteString("ask:    jarvis-mq board post --kind question --to <job|all> \"...\"\n")
	sb.WriteString("answer: jarvis-mq board post --kind answer --reply-to <post-id> \"...\"\n")
	sb.WriteString("claim:  jarvis-mq board claim <path...> --reason \"...\"  /  release: jarvis-mq board release\n")
	fmt.Fprint(e.out, sb.String())
	return nil
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

// ------------------------------------------------------------ claim commands

// boardRepoRels maps the command-line paths to repo-relative, non-ignored
// paths.
func (e *boardEnv) boardRepoRels(paths []string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		rel := e.repoRel(p)
		if rel == "" || e.claimIgnored(rel) {
			continue
		}
		out = append(out, rel)
	}
	return out
}

// boardCheck reports the conflicts for the given paths across the job's
// channels without claiming them. Conflicts exit 1 (scriptable); a clean
// check prints one line and exits 0.
func boardCheck(e *boardEnv, paths []string) error {
	rels := e.boardRepoRels(paths)
	if len(rels) == 0 {
		fmt.Fprintln(e.out, "nothing to check (no repo-relative, non-ignored paths)")
		return nil
	}
	conflicts, err := boardCheckChannels(e, rels)
	if err != nil {
		return err
	}
	if len(conflicts) == 0 {
		fmt.Fprintf(e.out, "no conflicts for %s\n", strings.Join(rels, ", "))
		return nil
	}
	for _, c := range conflicts {
		fmt.Fprintf(e.out, "conflict: %s is claimed by job %s\n", c.Path, c.ByJob)
	}
	return fmt.Errorf("board: %d conflict(s)", len(conflicts))
}

func boardCheckChannels(e *boardEnv, rels []string) ([]msgboard.Conflict, error) {
	var conflicts []msgboard.Conflict
	for _, ch := range e.Channels() {
		c, err := e.board.Check(ch, e.jobID, rels)
		if err != nil {
			return nil, err
		}
		conflicts = append(conflicts, c...)
	}
	return conflicts, nil
}

// boardClaim claims the paths for this job (atomically, all or nothing)
// and publishes board.<channel>.claim so the claim lands on the log too.
// A conflict is an error: the claimer needs the answer now.
func boardClaim(e *boardEnv, reason string, paths []string) error {
	rels := e.boardRepoRels(paths)
	if len(rels) == 0 {
		return errors.New("board: nothing to claim (no repo-relative, non-ignored paths)")
	}
	conflicts, err := boardCheckChannels(e, rels)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		for _, c := range conflicts {
			fmt.Fprintf(e.out, "conflict: %s is claimed by job %s\n", c.Path, c.ByJob)
		}
		return fmt.Errorf("board: %d conflict(s) — coordinate with the holder or wait for the claim to expire", len(conflicts))
	}
	for _, ch := range e.Channels() {
		if err := e.board.Claim(ch, e.jobID, rels); err != nil {
			return err
		}
	}
	data := map[string]any{
		"id":     boardMustID(),
		"from":   e.identity,
		"job":    e.jobID,
		"model":  e.model,
		"kind":   "claim",
		"reason": reason,
		"repo":   e.repo,
	}
	// paths go as a JSON array through the event data.
	pathsAny := make([]any, 0, len(rels))
	for _, r := range rels {
		pathsAny = append(pathsAny, r)
	}
	data["paths"] = pathsAny
	for _, ch := range e.Channels() {
		if err := e.publishBoard(ch, "claim", data); err != nil {
			return err
		}
	}
	fmt.Fprintf(e.out, "claimed %s\n", strings.Join(rels, ", "))
	return nil
}

func boardMustID() string {
	id, err := boardNewID()
	if err != nil {
		return ""
	}
	return id
}

// boardRelease drops every claim this job holds in its channels and
// publishes the release for the log.
func boardRelease(e *boardEnv) error {
	for _, ch := range e.Channels() {
		if err := e.board.Release(ch, e.jobID); err != nil {
			return err
		}
		data := map[string]any{
			"id":   boardMustID(),
			"from": e.identity,
			"job":  e.jobID,
			"kind": "release",
		}
		if err := e.publishBoard(ch, "release", data); err != nil {
			return err
		}
	}
	fmt.Fprintf(e.out, "released claims of %s on %s\n", e.jobID, strings.Join(e.Channels(), ", "))
	return nil
}

// boardCheckStaged is the git pre-commit check: the staged paths that
// another live job claims block the commit (exit 1).
func boardCheckStaged(e *boardEnv) error {
	cmd := exec.Command("git", "diff", "--cached", "--name-only")
	if e.repo != "" {
		cmd.Dir = e.repo
	}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("board: git diff --cached: %w", err)
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		if s := strings.TrimSpace(line); s != "" {
			files = append(files, s)
		}
	}
	if len(files) == 0 {
		fmt.Fprintln(e.out, "nothing staged")
		return nil
	}
	rels := e.boardRepoRels(files)
	if len(rels) == 0 {
		fmt.Fprintln(e.out, "no claimable staged paths")
		return nil
	}
	conflicts, err := boardCheckChannels(e, rels)
	if err != nil {
		return err
	}
	if len(conflicts) == 0 {
		fmt.Fprintf(e.out, "staged files are clear (%d)\n", len(rels))
		return nil
	}
	for _, c := range conflicts {
		fmt.Fprintf(e.out, "conflict: staged %s is claimed by job %s\n", c.Path, c.ByJob)
	}
	return fmt.Errorf("board: %d staged conflict(s) — unstage them or coordinate with the holder", len(conflicts))
}

// ------------------------------------------------------------------- the hook

// runBoardHook is `jarvis-mq board hook`: it reads one Claude Code hook
// JSON document from stdin and either prints the PreToolUse
// additionalContext envelope, blocks a Stop (exit 2, reason on stderr),
// or stays silent. It fails open on everything: a bad document, a dead
// Redis, a missing job id, a switched-off plugin — all print nothing and
// return 0.
func runBoardHook(stdin io.Reader, stdout, stderr io.Writer, e *boardEnv) (code int) {
	defer func() {
		if r := recover(); r != nil {
			// Fail open: a panic in the board path must never break the
			// round's tool call or stop.
			code = 0
		}
	}()
	if e == nil || e.board == nil || e.jobID == "" || e.identity == "" {
		return 0
	}
	if !boardPluginEnabled(e.settings) {
		return 0
	}
	var in struct {
		HookEventName  string         `json:"hook_event_name"`
		ToolName       string         `json:"tool_name"`
		ToolInput      map[string]any `json:"tool_input"`
		StopHookActive bool           `json:"stop_hook_active"`
	}
	if err := json.NewDecoder(stdin).Decode(&in); err != nil {
		return 0
	}
	switch in.HookEventName {
	case "PreToolUse":
		return boardPreToolUseHook(in.ToolName, in.ToolInput, stdout, stderr, e)
	case "Stop":
		return boardStopHook(in.StopHookActive, stderr, e)
	}
	return 0
}

var boardEditTools = map[string]bool{
	"Edit": true, "Write": true, "MultiEdit": true, "NotebookEdit": true,
}

func boardPreToolUseHook(toolName string, toolInput map[string]any, stdout, stderr io.Writer, e *boardEnv) int {
	var parts []string

	// 1. Presence: refresh this job's touch on every channel (throttled
	//    to one write per 30s inside the store).
	for _, ch := range e.Channels() {
		_ = e.board.Touch(ch, e.jobID)
	}

	// 2. Unread posts, injected oldest first and cursor advanced.
	for _, ch := range e.Channels() {
		posts, cursor, err := boardUnreadChannel(e, ch)
		if err != nil {
			continue // fail open on one channel, keep the others
		}
		if len(posts) > 0 {
			var sb strings.Builder
			fmt.Fprintf(&sb, "BOARD: %d unread post(s) on %s:\n", len(posts), ch)
			for _, p := range posts {
				fmt.Fprintf(&sb, "  %s %s (%s): %s\n", p.TS, p.From, p.Kind, oneLine(p.Text))
			}
			parts = append(parts, strings.TrimRight(sb.String(), "\n"))
		}
		if cursor != "" {
			_ = e.board.SetCursor(e.jobID, ch, cursor)
		}
	}

	// 3. Edit tools: the claim check, then the implicit claim.
	if boardEditTools[toolName] {
		path := ""
		for _, key := range []string{"file_path", "notebook_path", "path"} {
			if s, ok := toolInput[key].(string); ok && s != "" {
				path = s
				break
			}
		}
		if rel := e.repoRel(path); rel != "" && !e.claimIgnored(rel) {
			conflicts, err := boardCheckChannels(e, []string{rel})
			if err != nil {
				return 0 // fail open: a claims error never blocks the edit
			}
			if len(conflicts) > 0 {
				c := conflicts[0]
				fmt.Fprintf(stderr, "jarvis-mq board: %s is claimed by job %s — ask it (jarvis-mq board post --kind question --to %s \"why %s?\") or wait for its claim to expire.\n", rel, c.ByJob, c.ByJob, rel)
				return 2
			}
			for _, ch := range e.Channels() {
				if err := e.board.Claim(ch, e.jobID, []string{rel}); err != nil {
					// Raced into a conflict or a dead Redis: warn, do not
					// block — the pre-commit hook is the hard gate.
					fmt.Fprintf(stderr, "jarvis-mq board: implicit claim of %s failed: %v\n", rel, err)
				}
			}
			parts = append(parts, fmt.Sprintf("CLAIM: %s is claimed for job %s (release with jarvis-mq board release).", rel, e.jobID))
		}
	}

	ctx := strings.Join(parts, "\n")
	if ctx == "" {
		return 0
	}
	if err := json.NewEncoder(stdout).Encode(map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     "PreToolUse",
			"additionalContext": capBoardContext(ctx, boardHookMaxBytes),
		},
	}); err != nil {
		return 0 // fail open
	}
	return 0
}

// boardStopHook blocks the stop once when a question addressed to this
// job (or to all) is unanswered: exit 2 with the question on stderr, the
// way the owner-message hook does. stop_hook_active means the block
// already fired — never loop on it.
func boardStopHook(stopHookActive bool, stderr io.Writer, e *boardEnv) int {
	if stopHookActive {
		return 0
	}
	for _, ch := range e.Channels() {
		posts, _, err := e.board.Read(ch, "", boardStopScan)
		if err != nil {
			continue // fail open
		}
		for i, p := range posts {
			if p.Kind != "question" {
				continue
			}
			if p.Job != e.jobID && p.Job != "all" {
				continue
			}
			if p.From == e.identity {
				continue // my own question blocks nobody
			}
			answered := false
			for _, a := range posts[i+1:] {
				if a.Kind == "answer" && a.Job == e.jobID {
					answered = true
					break
				}
			}
			if answered {
				continue
			}
			fmt.Fprintf(stderr, "jarvis-mq board: unanswered question on %s from %s: %s\nAnswer it before stopping: jarvis-mq board post --kind answer --to %s \"...\"\n", ch, p.From, oneLine(p.Text), p.From)
			return 2
		}
	}
	return 0
}

// capBoardContext truncates to n bytes on a rune boundary.
func capBoardContext(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}
