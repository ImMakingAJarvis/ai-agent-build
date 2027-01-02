// bots.go: the per-user bot hub (mu-5, docs/multi-user.md §4).
//
// One jarvis-chat process runs N discordgo clients — one per user whose
// record in users.json carries a bot.secret — plus the legacy env bot,
// which keeps running as the default owner until Nathan's record carries
// a secret of its own (the record wins when both exist). The token is
// read from the secrets store by the record's key name and never written
// anywhere.
// The hub reconciles the running set against users.json on a 30s mtime
// poll and on SIGHUP.
package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/config"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/hermes"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/memory"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/models"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/photomind"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/voices"
)

// brainRatePerMin is the per-user rate limit for messages that reach the
// brain (docs/multi-user.md §4): ten per minute, then one notice.
const brainRatePerMin = 10

const rateLimitNotice = "Easy on the messages — I only take about ten a minute from each of you."

// botDeps is everything a per-user handler needs, shared across bots.
type botDeps struct {
	confDir   string
	voice     *voices.Voice
	modelName string
	ollama    hermes.ChatClient
	photoSvc  *photomind.Service
	mem       *memory.Client
	history   *historyStore
	limiter   *rateLimiter

	agentsMu sync.Mutex
	agents   map[string]*hermes.Agent
}

// agentFor returns the Hermes agent bound to one user, created on first
// use: each user's classification history and memory scoping stay theirs.
func (d *botDeps) agentFor(u users.User) *hermes.Agent {
	d.agentsMu.Lock()
	defer d.agentsMu.Unlock()
	if a, ok := d.agents[u.ID]; ok {
		return a
	}
	agent := hermes.New(hermes.Config{
		Model:       d.modelName,
		MaxHistory:  20,
		AccessLevel: config.AccessFull,
		ChatSlot:    models.ChatSlotFromEnv(),
	})
	agent.SetOllamaClient(d.ollama)
	for _, action := range hermes.DefaultActions() {
		agent.Register(action)
	}
	// Memory is scoped per user (§6): a member sees only their own chunks
	// (repo docs stay visible to everyone); the owner role searches
	// unscoped.
	agent.Register(hermes.MemoryActionScoped(d.mem, memScope(u)))
	d.agents[u.ID] = agent
	return agent
}

// memScope is the owner filter for u's memory searches: empty for the
// owner role (unscoped), the user id for everyone else.
func memScope(u users.User) string {
	if u.Role == users.RoleOwner {
		return ""
	}
	return users.Resolve(u.ID)
}

// memScopeOwner is memScope for a chat message (docs/multi-user.md §6).
func memScopeOwner(in chat.Incoming) string {
	if in.OwnerRole == users.RoleOwner {
		return ""
	}
	return users.Resolve(in.Owner)
}

// ownerOnlyCommand reports whether content is a daemon command members
// may not run (docs/multi-user.md §4: members get plain chat, !build/!fix,
// !photo*).
func ownerOnlyCommand(content string) bool {
	c := strings.ToLower(strings.TrimSpace(content))
	for _, p := range []string{
		"!igpu", "!opus", "!pause", "!restart", "!automode", "!auto_mode",
		"!fullauto", "!full_auto", "!keepgoing", "!keep_going", "!review",
		"!fixnow",
	} {
		if strings.HasPrefix(c, p) {
			return true
		}
	}
	return false
}

// rateLimiter is the per-user sliding-window guard: allow reports whether
// owner may send another brain-bound message; notice is true when the
// caller should send the one-per-minute rate-limit notice.
type rateLimiter struct {
	mu         sync.Mutex
	perMin     int
	hits       map[string][]time.Time
	lastNotice map[string]time.Time
}

func newRateLimiter(perMin int) *rateLimiter {
	return &rateLimiter{
		perMin:     perMin,
		hits:       make(map[string][]time.Time),
		lastNotice: make(map[string]time.Time),
	}
}

func (r *rateLimiter) allow(owner string) (ok, notice bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	var kept []time.Time
	for _, t := range r.hits[owner] {
		if now.Sub(t) < time.Minute {
			kept = append(kept, t)
		}
	}
	if len(kept) >= r.perMin {
		r.hits[owner] = kept
		notice = now.Sub(r.lastNotice[owner]) >= time.Minute
		if notice {
			r.lastNotice[owner] = now
		}
		return false, notice
	}
	r.hits[owner] = append(kept, now)
	return true, false
}

// secretToken reads one secret from the store by name. The store lives at
// ~/.local/share/jarvis/secrets (the same dir the dashboard serves and
// brave.go reads). Never log or store the value.
func secretToken(name string) (string, error) {
	home, _ := os.UserHomeDir()
	store, err := secrets.Open(filepath.Join(home, ".local", "share", "jarvis"))
	if err != nil {
		return "", err
	}
	return store.Get(name)
}

// botSpec is one planned bot: a user record plus its resolved token.
type botSpec struct {
	user    users.User
	token   string
	ownerID string // the Discord snowflake this bot DMs
}

// planBots works out the bot set that users.json asks for. A user needs a
// bot.secret (read through tokenFn, so tests never touch the real store)
// and a discord_user_id; a missing secret is logged and skipped, not
// fatal. The legacy env token covers the default owner only while his record carries
// no secret of its own — once it does, the record wins.
func planBots(us []users.User, legacyToken, legacyOwner string, tokenFn func(string) (string, error)) (map[string]botSpec, []error) {
	want := make(map[string]botSpec)
	var errs []error
	for _, u := range us {
		if u.Disabled {
			continue
		}
		if u.Bot == nil || u.Bot.Secret == "" {
			continue // no bot of their own; legacy may cover the owner
		}
		if u.DiscordUserID == "" {
			errs = append(errs, fmt.Errorf("bot for %s: no discord_user_id, skipping", u.ID))
			continue
		}
		token, err := tokenFn(u.Bot.Secret)
		if err != nil {
			errs = append(errs, fmt.Errorf("bot for %s: secret %s not found", u.ID, u.Bot.Secret))
			continue
		}
		want[u.ID] = botSpec{user: u, token: token, ownerID: u.DiscordUserID}
	}
	if _, ok := want[users.DefaultOwner]; !ok && legacyToken != "" {
		owner, _ := users.Get(us, users.DefaultOwner)
		if owner.ID == "" {
			owner = users.DefaultUser()
		}
		want[users.DefaultOwner] = botSpec{user: owner, token: legacyToken, ownerID: legacyOwner}
	}
	return want, errs
}

// liveBot is a running client.
type liveBot struct {
	spec botSpec
	d    *chat.Discord
}

// botHub owns the running bot set and reconciles it against users.json.
type botHub struct {
	deps        *botDeps
	legacyToken string
	legacyOwner string

	mu     sync.Mutex
	bots   map[string]*liveBot
	sig    string // users.json mtime|size signature
	stopCh chan struct{}
}

func newBotHub(deps *botDeps, legacyToken, legacyOwner string) *botHub {
	return &botHub{
		deps:        deps,
		legacyToken: legacyToken,
		legacyOwner: legacyOwner,
		bots:        make(map[string]*liveBot),
		stopCh:      make(chan struct{}),
	}
}

// start reconciles once, then watches users.json (30s poll) and SIGHUP.
func (h *botHub) start() {
	h.reconcile()
	go h.watch()
}

func (h *botHub) watch() {
	path := users.DefaultPath()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	for {
		select {
		case <-ticker.C:
			if sig, err := fileSig(path); err == nil && sig != h.currentSig() {
				h.reload()
			}
		case <-hup:
			h.reload()
		case <-h.stopCh:
			return
		}
	}
}

func (h *botHub) currentSig() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sig
}

func (h *botHub) reload() {
	h.reconcile()
}

// fileSig is an mtime|size signature of a file.
func fileSig(path string) (string, error) {
	st, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d|%d", st.ModTime().UnixNano(), st.Size()), nil
}

// reconcile starts, stops and restarts bots so the running set matches
// what users.json asks for.
func (h *botHub) reconcile() {
	path := users.DefaultPath()
	sig, _ := fileSig(path)
	h.mu.Lock()
	h.sig = sig
	h.mu.Unlock()

	us, err := users.Load(path)
	if err != nil {
		log.Printf("jarvis-chat: users load failed, keeping current bots: %v", err)
		return
	}
	want, errs := planBots(us, h.legacyToken, h.legacyOwner, secretToken)
	for _, e := range errs {
		log.Printf("jarvis-chat: %v", e)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	for id, lb := range h.bots {
		w, ok := want[id]
		if !ok || w.token != lb.spec.token || w.ownerID != lb.spec.ownerID {
			log.Printf("jarvis-chat: stopping bot for %s", id)
			lb.d.Close()
			delete(h.bots, id)
		}
	}
	ids := make([]string, 0, len(want))
	for id := range want {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if _, ok := h.bots[id]; ok {
			continue
		}
		h.startBotLocked(want[id])
	}
}

func (h *botHub) startBotLocked(spec botSpec) {
	d, err := chat.NewDiscord(chat.Config{
		Token:        spec.token,
		OwnerID:      spec.ownerID,
		RefuseNotice: fmt.Sprintf("This bot belongs to %s; it only talks to them.", spec.user.DisplayName),
		// Missed DMs: Discord does not queue gateway events for a bot that
		// is down, so the cursor file lets this bot fetch and run whatever
		// arrived while it was away (internal/chat/catchup.go).
		StateFile:     catchUpStateFile(spec.user.ID),
		CatchUpWindow: catchUpWindow(),
		AuditHook: func(in chat.Incoming) {
			logAuditIncoming(spec.user.ID, in.Content)
		},
	})
	if err != nil {
		log.Printf("jarvis-chat: bot for %s failed to start: %v", spec.user.ID, err)
		return
	}
	h.bots[spec.user.ID] = &liveBot{spec: spec, d: d}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("jarvis-chat: listen panic for user %s: %v", spec.user.ID, r)
			}
		}()
		if err := d.Listen(); err != nil {
			log.Printf("jarvis-chat: listen error for user %s: %v", spec.user.ID, err)
		}
	}()
	d.OnMessage(daemonHandler(d, h.deps, spec.user))
	d.OnAnswer(answerFromDiscord(spec.user.ID))
}

// primary is the bot capability-result notices go through: the default
// owner's, or the first available (the legacy single-user shape).
func (h *botHub) primary() *chat.Discord {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lb, ok := h.bots[users.DefaultOwner]; ok {
		return lb.d
	}
	for _, lb := range h.bots {
		return lb.d
	}
	return nil
}

// forOwner is the bot that talks to owner, else the primary.
func (h *botHub) forOwner(owner string) messenger {
	h.mu.Lock()
	lb, ok := h.bots[users.Resolve(owner)]
	h.mu.Unlock()
	if ok {
		return lb.d
	}
	if d := h.primary(); d != nil {
		return d
	}
	return nil
}

// count is the number of running bots (for the startup log line).
func (h *botHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.bots)
}

// stop closes every client and ends the watcher.
func (h *botHub) stop() {
	close(h.stopCh)
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, lb := range h.bots {
		lb.d.Close()
		delete(h.bots, id)
	}
}
