package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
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
		Audit: jobops.FileAudit(jobops.DefaultAuditPath()),
	}
}

// mcpServer assembles the JSON-RPC server with the read tools registered.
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
					"required":             []string{"id"},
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
		},
	}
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