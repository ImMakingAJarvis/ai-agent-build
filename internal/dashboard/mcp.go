package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/boardoutbox"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/jobops"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/mcpserver"
)

// The dashboard's MCP endpoint (card jmc-5). One route, POST /mcp, speaking
// the JSON-RPC surface internal/mcpserver implements, guarded by its own
// bearer token rather than the Discord session: an MCP client is a program
// with no browser and no cookies, so requireLogin cannot gate it. The token
// file is the one jmc-3 writes (jobops.LoadTokens); the dashboard reads it
// read-only and picks it up again when its mtime moves, so a rotation or a
// revocation needs no restart.
//
// Everything here is a READ. The write tools (add/requeue/stop) are later
// cards; the rules in jobops already refuse a reader on every write, and the
// callers below carry the token's own role, so a write card only has to add
// the tool — never re-implement who may do what.

// mcpTokenPath is where the bearer tokens live. JOBOPS_TOKENS overrides it
// (the compose service sets it); the default is jmc-3's path.
func mcpTokenPath() string {
	if p := os.Getenv("JOBOPS_TOKENS"); p != "" {
		return p
	}
	return jobops.DefaultTokenPath()
}

// mcpAuthKey carries the authenticated caller through the request context.
type mcpAuthKey struct{}

// mcpCaller returns the caller the bearer middleware authenticated. False
// when the handler ran without it — a programming error, not a caller error.
func mcpCaller(ctx context.Context) (jobops.Caller, bool) {
	c, ok := ctx.Value(mcpAuthKey{}).(jobops.Caller)
	return c, ok
}

// mcpCallerKnown reports whether the caller's role is one jobops has rules
// for. The token file is not validated on write, so an entry with a typo'd
// role would otherwise authenticate and then be refused on every operation.
func mcpCallerKnown(c jobops.Caller) bool {
	if c.ID == "" {
		return false
	}
	switch c.Role {
	case jobops.RoleOwner, jobops.RoleAgent, jobops.RoleReader:
		return true
	}
	return false
}

// tokenCache holds the parsed token file, re-read whenever the file's mtime
// or size moves. One mutex guards both the cache and the stat result, so two
// concurrent requests cannot both decide to reload and interleave.
type tokenCache struct {
	path string

	mu     sync.Mutex
	tokens jobops.Tokens
	mod    time.Time
	size   int64
	loaded bool
}

func newTokenCache(path string) *tokenCache { return &tokenCache{path: path} }

// lookup resolves a bearer token to its caller. A file that cannot be read
// (missing, malformed) yields no callers: a broken token file fails closed,
// it does not fail open to whoever was in it last.
func (c *tokenCache) lookup(bearer string) (jobops.Caller, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	fi, err := os.Stat(c.path)
	if err != nil {
		c.tokens, c.loaded = jobops.Tokens{}, false
		return jobops.Caller{}, false
	}
	if !c.loaded || !fi.ModTime().Equal(c.mod) || fi.Size() != c.size {
		toks, err := jobops.LoadTokens(c.path)
		if err != nil {
			c.tokens, c.loaded = jobops.Tokens{}, false
			c.mod, c.size = fi.ModTime(), fi.Size()
			return jobops.Caller{}, false
		}
		c.tokens, c.loaded = toks, true
		c.mod, c.size = fi.ModTime(), fi.Size()
	}
	if bearer == "" {
		return jobops.Caller{}, false
	}
	return c.tokens.Lookup(bearer)
}

// requireMcpToken is the /mcp front door: the Authorization header is the
// only credential, and a missing or unknown one is a flat 401. The error
// text is deliberately identical for "no header" and "wrong token" — a
// caller that cannot tell them apart cannot probe which ids are real.
func (s *Server) requireMcpToken(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer, ok := bearerToken(r)
		if !ok {
			respondJSONStatus(w, map[string]any{"error": "bad token"}, http.StatusUnauthorized)
			return
		}
		caller, ok := s.mcpTokenCache().lookup(bearer)
		if !ok || !mcpCallerKnown(caller) {
			// A token whose role jobops does not know is as good as no
			// token: the rules would refuse it on every op anyway.
			respondJSONStatus(w, map[string]any{"error": "bad token"}, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(
			context.WithValue(r.Context(), mcpAuthKey{}, caller)))
	})
}

// bearerToken pulls the token out of "Authorization: Bearer <t>". The
// scheme match is case-insensitive per RFC 7235; the token itself is not
// trimmed of internal space (a token with one is not a token).
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) {
		return "", false
	}
	if !strings.EqualFold(h[:len(prefix)], prefix) {
		return "", false
	}
	return h[len(prefix):], true
}

// mcpOps builds the operations struct the handlers share. Audit points at
// jmc-3's log: reads are not audited by jobops itself, but the wiring is
// here so a write card finds the audit already attached.
func (s *Server) mcpOps(st *agentjob.Store) *jobops.Ops {
	return &jobops.Ops{
		Store: st,
		Audit: jobops.FileAudit(mcpAuditPath()),
	}
}

// mcpAuditPath is where jobops records every attempted write. JOBOPS_AUDIT
// overrides it (the same shape as JOBOPS_TOKENS above); the default is
// jmc-3's log.
func mcpAuditPath() string {
	if p := os.Getenv("JOBOPS_AUDIT"); p != "" {
		return p
	}
	return jobops.DefaultAuditPath()
}

// mcpServer assembles the JSON-RPC server with the read and write tools
// registered.
func (s *Server) mcpServer() *mcpserver.Server {
	return &mcpserver.Server{
		Name:    "jarvis-dashboard",
		Version: "1",
		Tools: []mcpserver.Tool{
			{
				Name:        "queue",
				Description: "The active job queue: ready, running and waiting jobs, one per line.",
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
				Handler:     s.mcpToolQueue,
			},
			{
				Name:        "job_show",
				Description: "One job's spec and state as JSON, plus the tail of its acceptance.txt.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string", "description": "job id"},
					},
					"required": []string{"id"},
				},
				Handler: s.mcpToolJobShow,
			},
			{
				Name:        "job_log",
				Description: "The tail of a job's output.txt (transcript.txt when that is empty).",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":    map[string]any{"type": "string", "description": "job id"},
						"lines": map[string]any{"type": "integer", "description": "1-400, default 80"},
					},
					"required": []string{"id"},
				},
				Handler: s.mcpToolJobLog,
			},
			{
				Name:        "jobs_recent",
				Description: "The most recently finished jobs with their status and error.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"n": map[string]any{"type": "integer", "description": "default 30"},
					},
				},
				Handler: s.mcpToolJobsRecent,
			},

			// The write tools (card jmc-6). Each one is jobops and
			// nothing else: the role, the paid-driver rule and the
			// "an agent changes only its own jobs" rule are the
			// jobops table, and the tool answers with one line
			// saying what changed — or with the refusal.
			{
				Name:        "job_add",
				Description: "Queue a new job. The caller is recorded on it, so an agent may change the jobs it created.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           map[string]any{"type": "string", "description": "job id, unique"},
						"title":        map[string]any{"type": "string"},
						"instructions": map[string]any{"type": "string", "description": "the job body the round reads"},
						"driver":       map[string]any{"type": "string", "description": "local (default), igpu, sonnet, opus, superagent — the paid ones need an owner"},
						"class":        map[string]any{"type": "string", "description": "fix, build (default) or background"},
						"priority":     map[string]any{"type": "integer", "description": "higher runs first within the class, default 0"},
						"depends_on":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "job ids this waits on"},
						"acceptance":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "acceptance criteria, written to acceptance.txt"},
					},
					"required": []string{"id", "title", "instructions"},
				},
				Handler: s.mcpToolJobAdd,
			},
			{
				Name:        "job_requeue",
				Description: "Put a job back in the queue, optionally re-setting its driver, class and priority.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":       map[string]any{"type": "string"},
						"driver":   map[string]any{"type": "string", "description": "a paid driver needs an owner"},
						"class":    map[string]any{"type": "string", "description": "fix, build or background"},
						"priority": map[string]any{"type": "integer"},
					},
					"required": []string{"id"},
				},
				Handler: s.mcpToolJobRequeue,
			},
			{
				Name:        "job_skip",
				Description: "Mark a job skipped: it leaves the queue for good and anything depending on it is parked.",
				InputSchema: mcpIDSchema,
				Handler:     s.mcpToolJobSkip,
			},
			{
				Name:        "job_hold",
				Description: "Take a ready job out of the active queue with a reason.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":     map[string]any{"type": "string"},
						"reason": map[string]any{"type": "string"},
					},
					"required": []string{"id"},
				},
				Handler: s.mcpToolJobHold,
			},
			{
				Name:        "job_release",
				Description: "Put a held job back to ready.",
				InputSchema: mcpIDSchema,
				Handler:     s.mcpToolJobRelease,
			},
			{
				Name:        "job_stop",
				Description: "Park a running job: its round is killed and it leaves the active queue.",
				InputSchema: mcpIDSchema,
				Handler:     s.mcpToolJobStop,
			},
			{
				Name:        "job_message",
				Description: "Append a line to a job's conversation log.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":   map[string]any{"type": "string"},
						"text": map[string]any{"type": "string"},
					},
					"required": []string{"id", "text"},
				},
				Handler: s.mcpToolJobMessage,
			},
			{
				Name:        "plan_upload",
				Description: "Upload a plan file and queue the planning job, as POST /api/plans does. Refused over 60 KB: split the plan.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"filename": map[string]any{"type": "string", "description": "plan file name, e.g. my-plan.md"},
						"text":     map[string]any{"type": "string", "description": "the whole plan, at most 60 KB"},
						"title":    map[string]any{"type": "string", "description": "plan name (default the file name)"},
						"class":    map[string]any{"type": "string", "description": "fix, build (default) or background"},
						"priority": map[string]any{"type": "integer", "description": "default 10"},
					},
					"required": []string{"filename", "text"},
				},
				Handler: s.mcpToolPlanUpload,
			},
			{
				Name:        "board_comment",
				Description: "Queue a comment on a work-board item (Plane), as jarvis-board comment does.",
				InputSchema: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"ref":  map[string]any{"type": "string", "description": "item ref, e.g. T2I-3"},
						"text": map[string]any{"type": "string"},
					},
					"required": []string{"ref", "text"},
				},
				Handler: s.mcpToolBoardComment,
			},
		},
	}
}

// mcpIDSchema is the schema of the tools that take nothing but a job id.
var mcpIDSchema = map[string]any{
	"type":       "object",
	"properties": map[string]any{"id": map[string]any{"type": "string", "description": "job id"}},
	"required":   []string{"id"},
}

// mcpJSON renders a value as the tool's text result.
func mcpJSON(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// mcpArgString reads a required string argument.
func mcpArgString(args map[string]any, name string) (string, error) {
	v, ok := args[name].(string)
	if !ok || v == "" {
		return "", fmt.Errorf("%s is required", name)
	}
	return v, nil
}

// mcpArgInt reads an optional bounded integer argument, clamped to [lo,hi].
func mcpArgInt(args map[string]any, name string, def, lo, hi int) int {
	n := def
	if v, ok := args[name].(float64); ok {
		n = int(v)
	} else if v, ok := args[name].(int); ok {
		n = v
	}
	if n < lo {
		n = lo
	}
	if n > hi {
		n = hi
	}
	return n
}

// mcpLine is the one-line-per-job rendering the read tools share:
// id, status, driver, class/priority, title.
func mcpLine(j agentjob.Job) string {
	title := strings.ReplaceAll(j.Title, "\n", " ")
	if len(title) > 90 {
		title = title[:87] + "..."
	}
	class := j.Class
	if class == "" {
		class = "-"
	}
	return fmt.Sprintf("%s  %s  %s  %s/%d  %s",
		j.ID, j.Status, orDash(j.Driver), class, j.Priority, title)
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// mcpToolQueue lists the active queue. jobops.Queue already filters to
// ready/running/waiting/claimed and applies the caller's role.
func (s *Server) mcpToolQueue(ctx context.Context, args map[string]any) (string, error) {
	caller, ok := mcpCaller(ctx)
	if !ok {
		return "", errors.New("unauthenticated")
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		return "", err
	}
	jobs, err := s.mcpOps(st).Queue(caller)
	if err != nil {
		return "", err
	}
	lines := make([]string, 0, len(jobs))
	for _, j := range jobs {
		lines = append(lines, mcpLine(j))
	}
	if len(lines) == 0 {
		return "queue is empty", nil
	}
	return strings.Join(lines, "\n"), nil
}

// mcpToolJobShow renders one job's spec and state, plus the tail of
// acceptance.txt when the job has one.
func (s *Server) mcpToolJobShow(ctx context.Context, args map[string]any) (string, error) {
	caller, ok := mcpCaller(ctx)
	if !ok {
		return "", errors.New("unauthenticated")
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		return "", err
	}
	j, err := s.mcpOps(st).Show(caller, id)
	if err != nil {
		return "", err
	}

	out, err := mcpJSON(map[string]any{"spec": j.Spec, "state": j.State})
	if err != nil {
		return "", err
	}
	// acceptance.txt is the owner's acceptance criteria; a job without one
	// simply has no section.
	if tail, err := mcpTailLines(filepath.Join(st.JobDir(id), "acceptance.txt"), 30); err == nil && strings.TrimSpace(tail) != "" {
		out += "\n\n--- acceptance.txt (last 30 lines) ---\n" + tail
	}
	return out, nil
}

// mcpToolJobLog tails a job's log: output.txt, falling back to
// transcript.txt when output is empty (the runner leaves only a transcript
// for rounds that produced no output).
func (s *Server) mcpToolJobLog(ctx context.Context, args map[string]any) (string, error) {
	caller, ok := mcpCaller(ctx)
	if !ok {
		return "", errors.New("unauthenticated")
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		return "", err
	}
	if _, err := s.mcpOps(st).Show(caller, id); err != nil {
		return "", err
	}
	lines := mcpArgInt(args, "lines", 80, 1, 400)

	dir := st.JobDir(id)
	body, err := mcpTailLines(filepath.Join(dir, "output.txt"), lines)
	if err != nil || strings.TrimSpace(body) == "" {
		body, err = mcpTailLines(filepath.Join(dir, "transcript.txt"), lines)
		if err != nil {
			return "no log for this job yet", nil
		}
	}
	if strings.TrimSpace(body) == "" {
		return "no log for this job yet", nil
	}
	return body, nil
}

// mcpToolJobsRecent lists the most recently finished jobs, newest first.
func (s *Server) mcpToolJobsRecent(ctx context.Context, args map[string]any) (string, error) {
	if _, ok := mcpCaller(ctx); !ok {
		return "", errors.New("unauthenticated")
	}
	n := mcpArgInt(args, "n", 30, 1, 200)
	st, err := s.openAgentJobStore()
	if err != nil {
		return "", err
	}
	all, err := st.List()
	if err != nil {
		return "", err
	}

	type recent struct {
		job        agentjob.Job
		finishedAt string
	}
	finished := make([]recent, 0, n)
	for _, j := range all {
		switch j.Status {
		case agentjob.Done, agentjob.Failed, agentjob.Skipped:
			finished = append(finished, recent{job: j, finishedAt: j.State.FinishedAt})
		}
	}
	// Newest first by finish time; jobs with no finish time sort last.
	sort.SliceStable(finished, func(i, k int) bool {
		return finished[i].finishedAt > finished[k].finishedAt
	})
	if len(finished) > n {
		finished = finished[:n]
	}

	lines := make([]string, 0, len(finished))
	for _, f := range finished {
		line := mcpLine(f.job)
		if e := f.job.State.Error; e != "" {
			line += "  error=" + oneLine(e)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "no finished jobs", nil
	}
	return strings.Join(lines, "\n"), nil
}

func oneLine(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// mcpTailLines returns the last n lines of a file, reading backwards so a
// multi-megabyte transcript never lands whole in memory. A missing file is
// an error; an empty one is an empty string.
func mcpTailLines(path string, n int) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()

	const chunk = 8192
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	pos := fi.Size()
	var buf []byte
	for pos > 0 {
		read := int64(chunk)
		if read > pos {
			read = pos
		}
		pos -= read
		blk := make([]byte, read)
		if _, err := f.ReadAt(blk, pos); err != nil && err != io.EOF {
			return "", err
		}
		buf = append(blk, buf...)
		if strings.Count(string(buf), "\n") > n+1 {
			break
		}
	}

	lines := strings.Split(strings.TrimRight(string(buf), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

// --- the write tools (card jmc-6) -----------------------------------------
//
// Every job tool below is jobops and nothing else. The pattern is the same
// in all of them: authenticate, read the arguments, call the one Ops method,
// and answer with a single line saying what changed — or return the error,
// which the dispatcher renders as isError. A refusal from the rules
// (ErrForbidden, a paid driver, a job the caller did not create) is just an
// error like any other: the tool does not soften it.

// mcpWrite returns the authenticated caller and the job operations. It is
// the front of every write tool: an unauthenticated context is a
// programming error (the route's middleware put the caller there), and a
// reader is refused here for the two tools that are not job operations.
func (s *Server) mcpWrite(ctx context.Context) (*jobops.Ops, jobops.Caller, error) {
	caller, ok := mcpCaller(ctx)
	if !ok {
		return nil, jobops.Caller{}, errors.New("unauthenticated")
	}
	st, err := s.openAgentJobStore()
	if err != nil {
		return nil, caller, err
	}
	return s.mcpOps(st), caller, nil
}

// mcpArgOptString reads an optional string argument.
func mcpArgOptString(args map[string]any, name string) string {
	s, _ := args[name].(string)
	return strings.TrimSpace(s)
}

// mcpArgStrings reads an optional array of strings.
func mcpArgStrings(args map[string]any, name string) []string {
	raw, ok := args[name].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// mcpArgOptInt reads an optional integer argument; ok is false when the
// caller did not send one (which is not the same as sending 0).
func mcpArgOptInt(args map[string]any, name string) (int, bool) {
	v, ok := args[name].(float64)
	if !ok {
		return 0, false
	}
	return int(v), true
}

// mcpDone is the one-line answer of a write: what the tool did, and the
// job's own line when there is one to show.
func mcpDone(verb string, j agentjob.Job) string {
	return verb + " " + mcpLine(j)
}

// mcpJobAdd queues a job. The caller is recorded on it (jobops.Add sets
// Spec.CreatedBy), so the same agent may requeue or skip it later; the
// paid-driver rule is jobops', not this tool's.
func (s *Server) mcpToolJobAdd(ctx context.Context, args map[string]any) (string, error) {
	ops, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	title, err := mcpArgString(args, "title")
	if err != nil {
		return "", err
	}
	instructions, err := mcpArgString(args, "instructions")
	if err != nil {
		return "", err
	}

	driver := mcpArgOptString(args, "driver")
	if driver == "" {
		driver = "local"
	}
	class := mcpArgOptString(args, "class")
	if class == "" {
		class = agentjob.ClassBuild
	}
	switch class {
	case agentjob.ClassFix, agentjob.ClassBuild, agentjob.ClassBackground:
	default:
		return "", fmt.Errorf("class must be fix, build or background")
	}
	priority := 0
	if n, ok := mcpArgOptInt(args, "priority"); ok {
		if n < 0 {
			return "", fmt.Errorf("priority must not be negative")
		}
		priority = n
	}

	spec := agentjob.Spec{
		ID:           id,
		Title:        title,
		Instructions: instructions,
		Driver:       driver,
		Class:        class,
		Priority:     priority,
		DependsOn:    mcpArgStrings(args, "depends_on"),
		Source:       "mcp",
	}
	j, err := ops.Add(caller, spec)
	if err != nil {
		return "", err
	}
	if acc := mcpArgStrings(args, "acceptance"); len(acc) > 0 {
		// acceptance.txt is what job_show reads back and what the
		// round's own gate checks against; a job with criteria the
		// store cannot hold is worse than one without them.
		st, err := s.openAgentJobStore()
		if err != nil {
			return "", err
		}
		body := strings.Join(acc, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(st.JobDir(j.ID), "acceptance.txt"), []byte(body), 0o644); err != nil {
			return "", fmt.Errorf("job %s queued but acceptance.txt was not written: %v", j.ID, err)
		}
		return mcpDone("queued", j) + fmt.Sprintf("  (%d acceptance criteria)", len(acc)), nil
	}
	return mcpDone("queued", j), nil
}

// mcpToolJobRequeue puts a job back in the queue, changing what the caller
// asked to change and leaving the rest alone.
func (s *Server) mcpToolJobRequeue(ctx context.Context, args map[string]any) (string, error) {
	ops, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	opts := jobops.RequeueOpts{
		Driver: mcpArgOptString(args, "driver"),
		Class:  mcpArgOptString(args, "class"),
	}
	if n, ok := mcpArgOptInt(args, "priority"); ok {
		opts.Priority = &n
	}
	if err := ops.Requeue(caller, id, opts); err != nil {
		return "", err
	}
	j, err := ops.Show(caller, id)
	if err != nil {
		// The requeue happened; a store that cannot read it back is the
		// tool's problem to report, not to hide.
		return "requeued " + id, nil
	}
	return mcpDone("requeued", j), nil
}

// mcpToolJobSkip marks a job skipped.
func (s *Server) mcpToolJobSkip(ctx context.Context, args map[string]any) (string, error) {
	return s.mcpSimpleJobOp(ctx, "skip", func(ops *jobops.Ops, c jobops.Caller, id string) error {
		return ops.Skip(c, id)
	}, args)
}

// mcpToolJobRelease puts a held job back to ready.
func (s *Server) mcpToolJobRelease(ctx context.Context, args map[string]any) (string, error) {
	return s.mcpSimpleJobOp(ctx, "released", func(ops *jobops.Ops, c jobops.Caller, id string) error {
		return ops.Release(c, id)
	}, args)
}

// mcpToolJobStop parks a running job.
func (s *Server) mcpToolJobStop(ctx context.Context, args map[string]any) (string, error) {
	return s.mcpSimpleJobOp(ctx, "stopped", func(ops *jobops.Ops, c jobops.Caller, id string) error {
		return ops.Stop(c, id)
	}, args)
}

// mcpSimpleJobOp runs the job tools that take only an id. past is the verb
// the answer starts with.
func (s *Server) mcpSimpleJobOp(ctx context.Context, past string, op func(*jobops.Ops, jobops.Caller, string) error, args map[string]any) (string, error) {
	ops, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	if err := op(ops, caller, id); err != nil {
		return "", err
	}
	return past + " " + id, nil
}

// mcpToolJobHold takes a ready job out of the active queue.
func (s *Server) mcpToolJobHold(ctx context.Context, args map[string]any) (string, error) {
	ops, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	if err := ops.Hold(caller, id, mcpArgOptString(args, "reason")); err != nil {
		return "", err
	}
	return "held " + id, nil
}

// mcpToolJobMessage appends to a job's conversation log.
func (s *Server) mcpToolJobMessage(ctx context.Context, args map[string]any) (string, error) {
	ops, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	id, err := mcpArgString(args, "id")
	if err != nil {
		return "", err
	}
	text, err := mcpArgString(args, "text")
	if err != nil {
		return "", err
	}
	if err := ops.Message(caller, id, text); err != nil {
		return "", err
	}
	return "message added to " + id, nil
}

// planToolMaxBytes is what plan_upload accepts. It is under
// planMaxTextBytes (64 KB) — the text that reaches the planner's prompt —
// so a plan the tool takes always fits the planner's window whole, even
// though the upload endpoint itself allows a 20 MB file.
const planToolMaxBytes = 60 << 10

// splitPlanText is the refusal for a plan that is too big for the planner.
const splitPlanText = "split the plan: the planner reads at most 64 KB"

// mcpToolPlanUpload uploads a plan through the same code path as
// POST /api/plans (uploadPlan), so an agent's plan and the owner's get the
// same epic record, plan job and board mirror.
func (s *Server) mcpToolPlanUpload(ctx context.Context, args map[string]any) (string, error) {
	_, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	if !jobops.MayWrite(caller) {
		return "", fmt.Errorf("caller %q may only read the queue", caller.ID)
	}
	filename, err := mcpArgString(args, "filename")
	if err != nil {
		return "", err
	}
	text, ok := args["text"].(string)
	if !ok || strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("text is required")
	}
	if len(text) > planToolMaxBytes {
		return "", errors.New(splitPlanText)
	}

	title := mcpArgOptString(args, "title")
	class := mcpArgOptString(args, "class")
	if class == "" {
		class = agentjob.ClassBuild
	}
	priority := planDefaultPriority
	if n, ok := mcpArgOptInt(args, "priority"); ok {
		priority = n
	}

	res, err := s.uploadPlan(ctx, caller.ID, filename, []byte(text), title, class, priority)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("uploaded plan %s (%d bytes): job %s %s, epic %s %s, planner %s",
		res.ID, res.Size, res.JobID, orDash(res.JobStatus), res.EpicID, orDash(res.EpicStatus), res.Planner), nil
}

// mcpToolBoardComment queues a comment on a work-board item, the write
// `jarvis-board comment` queues: one boardoutbox.Write the syncer delivers.
// The model prefix is the caller's identity, so the thread says who spoke.
func (s *Server) mcpToolBoardComment(ctx context.Context, args map[string]any) (string, error) {
	_, caller, err := s.mcpWrite(ctx)
	if err != nil {
		return "", err
	}
	if !jobops.MayWrite(caller) {
		return "", fmt.Errorf("caller %q may only read the queue", caller.ID)
	}
	ref, err := mcpArgString(args, "ref")
	if err != nil {
		return "", err
	}
	text, err := mcpArgString(args, "text")
	if err != nil {
		return "", err
	}

	ob, err := boardoutbox.Open(boardoutbox.Dir())
	if err != nil {
		return "", err
	}
	w, err := ob.Enqueue(boardoutbox.Write{
		Op:     boardoutbox.OpComment,
		Item:   ref,
		HTML:   mcpBoardHTML(caller.ID, text),
		Source: "mcp",
	})
	if err != nil {
		return "", err
	}
	return "comment queued on " + w.Item + " (" + w.ID + ")", nil
}

// mcpBoardHTML renders a board comment the way jarvis-board does: one
// paragraph, the caller's id as the prefix, newlines as breaks, everything
// else escaped (Plane renders the HTML).
func mcpBoardHTML(model, text string) string {
	escaped := html.EscapeString(strings.TrimSpace(model + ": " + text))
	return "<p>" + strings.ReplaceAll(escaped, "\n", "<br>") + "</p>"
}

// jobopsAuditResp is GET /api/jobops/audit (card jmc-7): the last hundred
// attempted job operations, newest first, plus the log file they came from.
// The dashboard only reads the durable JSONL jobops appends to — it never
// writes it, and it has no way to delete an entry.
type jobopsAuditResp struct {
	Entries []jobops.Entry `json:"entries"`
	Path    string         `json:"path"`
}

// jobopsAuditLimit is how many entries the card shows. The endpoint honours
// ?n= for anything else that wants to look further back, but never more
// than this — the log grows without bound and the page is a glance, not a
// search.
const jobopsAuditLimit = 100

// handleJobopsAudit serves GET /api/jobops/audit, owner only (the /settings
// card reads it). A missing log file is an empty list, not an error: no job
// operation has run yet. Refusals are in here too and are the point of the
// card — a bot that was told no is more worth reading than one that was
// helped.
func (s *Server) handleJobopsAudit(w http.ResponseWriter, r *http.Request) {
	n := jobopsAuditLimit
	if q := r.URL.Query().Get("n"); q != "" {
		v, err := strconv.Atoi(q)
		if err != nil || v <= 0 {
			http.Error(w, "n must be a positive number", http.StatusBadRequest)
			return
		}
		if v > jobopsAuditLimit {
			v = jobopsAuditLimit
		}
		n = v
	}
	path := mcpAuditPath()
	entries, err := jobops.ReadAudit(path, n)
	if err != nil {
		http.Error(w, "audit log: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if entries == nil {
		entries = []jobops.Entry{}
	}
	// jobops.ReadAudit reverses only when it actually truncated the file, so
	// a log shorter than n arrives oldest-first. The card says "newest
	// first" and means it, so sort here rather than word around it. The
	// slice is at most n entries either way, so this is cheap.
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].At.After(entries[j].At)
	})
	respondJSON(w, jobopsAuditResp{Entries: entries, Path: path})
}
