package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The engine runs with --log-disable, the dashboard container has no docker
// CLI and no docker socket, and the dashboard user cannot read the system
// journal — so systemd-style container state is not reachable from here at
// all. /logs shows what is: a /health probe of the engine (parsed into the
// model, context and loaded flag it reports) and tails of the jarvis
// state-dir logs.

const maxLogTail = 1 << 20

// logFiles are the tail-able logs, keyed by the ?file= value. The page's
// <select> must offer the same keys.
var logFiles = map[string]string{
	"agent":     "agent.log",
	"dashboard": "dashboard.log",
	"worker":    "worker-new.log",
	"ha":        "ha-publisher.log",
	"watchdog":  "watchdog.log",
	"swap":      "swap.log",
	"resourced": "resourced.log",
	"context":   "context-window.log",
}

func stateLogDir() string {
	if d := os.Getenv("JARVIS_STATE_DIR"); d != "" {
		return d
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = "/home/agent"
	}
	return filepath.Join(home, ".local", "state", "jarvis")
}

// engineHealth is the parsed subset of the engine's /health body. Strata and
// llama.cpp both answer with at least status; the rest may be absent.
type engineHealth struct {
	Status     string `json:"status"`
	Model      string `json:"model"`
	MaxContext int    `json:"max_context"`
	Loaded     bool   `json:"loaded"`
	Service    string `json:"service"`
}

// EngineStatus is the engine state shown on the logs page. Probe-based only:
// Healthy says whether the engine is serving, the parsed fields say what it
// is serving.
type EngineStatus struct {
	Healthy    bool   `json:"healthy"`
	Health     string `json:"health"`
	Model      string `json:"model,omitempty"`
	MaxContext int    `json:"max_context,omitempty"`
	Loaded     bool   `json:"loaded"`
	Service    string `json:"service,omitempty"`
}

func (s *Server) engineStatus(ctx context.Context) EngineStatus {
	st := EngineStatus{}
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	// Probe the engine itself; a stopped container and a hung server differ.
	req, _ := http.NewRequestWithContext(cctx, http.MethodGet, strings.TrimRight(s.engineClient.BaseURL, "/")+"/health", nil)
	resp, herr := s.engineClient.HTTP.Do(req)
	if herr != nil {
		st.Health = "unreachable: " + herr.Error()
		return st
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	st.Healthy = resp.StatusCode == http.StatusOK
	st.Health = fmt.Sprintf("HTTP %d %s", resp.StatusCode, strings.TrimSpace(string(b)))
	var h engineHealth
	if json.Unmarshal(b, &h) == nil {
		st.Model = h.Model
		st.MaxContext = h.MaxContext
		st.Loaded = h.Loaded
		st.Service = h.Service
	}
	return st
}

// tailFile returns the last n bytes of path, starting on a line boundary,
// plus the file's size and modification time.
func tailFile(path string, n int64) (string, int64, time.Time, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", 0, time.Time{}, err
	}
	trunc := fi.Size() > n
	if trunc {
		if _, err := f.Seek(fi.Size()-n, io.SeekStart); err != nil {
			return "", 0, time.Time{}, err
		}
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", 0, time.Time{}, err
	}
	s := string(b)
	if trunc {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return s, fi.Size(), fi.ModTime(), nil
}

// handleEngineLogs serves GET /api/engine/logs: engine status plus a log
// tail. ?file= picks one of the logFiles keys (default agent), ?tail=bytes.
func (s *Server) handleEngineLogs(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("file")
	if name == "" {
		name = "agent"
	}
	rel, ok := logFiles[name]
	if !ok {
		http.Error(w, "unknown log file", http.StatusBadRequest)
		return
	}
	tail := int64(64 << 10)
	if v := r.URL.Query().Get("tail"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			tail = min(n, maxLogTail)
		}
	}
	resp := struct {
		Engine       EngineStatus `json:"engine"`
		File         string       `json:"file"`
		Log          string       `json:"log"`
		Error        string       `json:"error,omitempty"`
		FileSize     int64        `json:"file_size"`
		FileModified time.Time    `json:"file_modified,omitempty"`
	}{Engine: s.engineStatus(r.Context()), File: name}
	log, size, mod, err := tailFile(filepath.Join(stateLogDir(), rel), tail)
	if err != nil {
		resp.Error = err.Error()
	} else {
		resp.FileSize = size
		resp.FileModified = mod
	}
	resp.Log = log
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache")
	json.NewEncoder(w).Encode(resp)
}

const logsPage = `<!doctype html><html lang="en"><head><meta charset=utf-8>
<meta name=viewport content="width=device-width,initial-scale=1">
<title>Jarvis logs</title>
<style>
:root{--bg:#0d1117;--fg:#c9d1d9;--muted:#8b949e;--border:#30363d;--card:#161b22;
--green:#3fb950;--red:#f85149;--blue:#58a6ff}
body{font:14px -apple-system,BlinkMacSystemFont,"Segoe UI",Helvetica,Arial,sans-serif;
margin:0;background:var(--bg);color:var(--fg)}
.topbar{background:var(--card);border-bottom:1px solid var(--border);padding:10px 16px;
display:flex;gap:16px;align-items:center;flex-wrap:wrap}
.topbar h1{font-size:1.05rem;font-weight:600;margin:0}
.topbar a{color:var(--blue);text-decoration:none;font-size:13px}
.topbar a:hover{text-decoration:underline}
.controls{padding:8px 16px;display:flex;gap:12px;align-items:center;flex-wrap:wrap;
font-size:13px;color:var(--muted)}
select{background:var(--bg);color:var(--fg);border:1px solid var(--border);
border-radius:6px;padding:4px 8px;font-size:13px}
#meta{font-size:12px}
#st{margin:8px 16px;padding:8px 12px;border-radius:6px;border:1px solid var(--border);
font-size:13px}
#st.ok{border-color:var(--green);color:var(--green)}
#st.bad{border-color:var(--red);color:var(--red)}
pre{margin:8px 16px 16px;background:#010409;border:1px solid var(--border);
border-radius:6px;padding:10px;overflow:auto;height:calc(100vh - 230px);
white-space:pre-wrap;word-break:break-word;
font:12.5px ui-monospace,SFMono-Regular,Menlo,monospace}
</style></head><body>
<div class=topbar><h1>Jarvis logs</h1><a href="/">&larr; dashboard</a><a href="/map">system map</a></div>
<div class=controls>
<label>file <select id=f>
<option value=agent>agent</option>
<option value=dashboard>dashboard</option>
<option value=worker>worker</option>
<option value=ha>ha</option>
<option value=watchdog>watchdog</option>
<option value=swap>swap window</option>
<option value=resourced>resource controller</option>
<option value=context>context window</option>
</select></label>
<span id=meta></span>
<label><input type=checkbox id=a checked> auto-refresh (5s)</label>
</div>
<div id=st>loading&hellip;</div>
<pre id=log></pre>
<script>
function fmtBytes(n){if(!n)return'';const u=['B','KB','MB','GB','TB'];let i=0;
while(n>=1024&&i<u.length-1){n/=1024;i++}return (i===0||n>=10?Math.round(n):n.toFixed(1))+' '+u[i]}
function fmtCtx(n){return n>=1024?Math.round(n/1024)+'K ctx':n+' ctx'}
async function load(){
 try{
  const r=await fetch('/api/engine/logs?file='+encodeURIComponent(f.value));
  const j=await r.json(),e=j.engine;
  if(e.healthy){
   st.className='ok';
   st.textContent='engine healthy'+(e.Model?' — '+e.Model:'')+
    (e.MaxContext?' · '+fmtCtx(e.MaxContext):'')+
    (e.Service?' · '+e.Service:'')+(e.Loaded?'':' · model NOT loaded');
  }else{
   st.className='bad';
   st.textContent='engine problem — '+e.health;
  }
  meta.textContent=j.file_size?fmtBytes(j.file_size)+(j.file_modified?' · updated '+new Date(j.file_modified).toLocaleString():''):'';
  const stick=log.scrollTop+log.clientHeight>=log.scrollHeight-20;
  log.textContent=j.error?('error: '+j.error):j.log;
  if(stick)log.scrollTop=log.scrollHeight;
 }catch(x){st.className='bad';st.textContent='dashboard fetch failed: '+x}
}
f.onchange=load;load();setInterval(()=>{if(a.checked)load()},5000);
</script></body></html>`

func (s *Server) handleLogsPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, logsPage)
}