// users.go: the "Add user" flow (plan card mu-6, contract in
// docs/multi-user.md §8): a dashboard page that walks the owner through
// creating a Discord application for another person or agent, stores the
// bot token in the existing secrets store under `discord-bot-<id>`, and
// writes the user record with internal/users. The token crosses the wire
// exactly once — in the POST body that stores it — and is never logged,
// echoed, or put in a URL (same rule as the secrets page).
//
// Owner-only in name: until mu-9 lands the dashboard has no login and
// every request is the owner (docs/multi-user.md §7), so no extra gate
// is added here — mu-9 puts /users behind the owner role.
//
// The record this writes is what mu-5's bot hub picks up: jarvis-chat
// polls users.json every 30 s and starts one client per record with a
// bot.secret, so saving here is all the flow does to "start the bot".
// The Test button validates the stored token against the Discord API
// (GET /users/@me with the Bot header) and reports online/offline.
package dashboard

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// botInvitePerms is the permission set the invite URL asks for
// (docs/multi-user.md §8): View Channels (1<<10) + Send Messages (1<<11)
// + Read Message History (1<<16). Enough for the bot to DM its user and
// read what they send; nothing else.
const botInvitePerms = (1 << 10) | (1 << 11) | (1 << 16) // 68608

// discordAPIBase is the Discord REST API the Test button probes. A var so
// tests point it at an httptest server; production never changes it.
var discordAPIBase = "https://discord.com/api/v10"

// discordIDRe is the snowflake rule: digits only. Both the application
// (client) id and the user's Discord id are snowflakes.
var discordIDRe = regexp.MustCompile(`^\d{6,25}$`)

// botTestTimeout bounds the Test button's probe of the Discord API.
const botTestTimeout = 8 * time.Second

type usersState struct {
	store     *secrets.Store
	usersPath string
	apiBase   string // discordAPIBase in production; overridden in tests
}

func initUsers(historyDir string) *usersState {
	store, err := secrets.Open(historyDir)
	if err != nil {
		panic("secrets store: " + err.Error())
	}
	return &usersState{
		store:     store,
		usersPath: users.DefaultPath(),
		apiBase:   discordAPIBase,
	}
}

// secretNameFor is the secrets-store key a user's bot token lives under
// (docs/multi-user.md §8: `discord-bot-<id>`).
func secretNameFor(id string) string { return "discord-bot-" + id }

// botInviteURL builds the OAuth2 invite URL for a bot application. The
// client id is public (docs/multi-user.md §8: shown, not secret); the
// token never appears in it.
func botInviteURL(clientID string) string {
	return fmt.Sprintf("https://discord.com/oauth2/authorize?client_id=%s&scope=bot&permissions=%d",
		clientID, botInvitePerms)
}

// userRow is one record as the page and GET /api/users show it: the
// secret *name* only, never its value.
type userRow struct {
	ID            string `json:"id"`
	DisplayName   string `json:"display_name"`
	Kind          string `json:"kind"`
	Role          string `json:"role"`
	ClientID      string `json:"client_id,omitempty"`
	BotSecret     string `json:"bot_secret,omitempty"`
	InviteURL     string `json:"invite_url,omitempty"`
	DiscordUserID string `json:"discord_user_id,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
}

func rowFor(u users.User) userRow {
	row := userRow{
		ID:            u.ID,
		DisplayName:   u.DisplayName,
		Kind:          u.Kind,
		Role:          u.Role,
		DiscordUserID: u.DiscordUserID,
		CreatedAt:     u.CreatedAt,
		Disabled:      u.Disabled,
	}
	if u.Bot != nil {
		row.BotSecret = u.Bot.Secret
		row.ClientID = u.Bot.ClientID
		if u.Bot.ClientID != "" {
			row.InviteURL = botInviteURL(u.Bot.ClientID)
		}
	}
	return row
}

func rowsFor(us []users.User) []userRow {
	rows := make([]userRow, 0, len(us))
	for _, u := range us {
		rows = append(rows, rowFor(u))
	}
	return rows
}

// usersPageData is the template data for GET /users.
type usersPageData struct {
	Users   []userRow
	LoadErr string // non-empty when users.json could not be parsed
}

// handleUsersPage renders GET /users: the user list and the add-user
// wizard (mu-6). A corrupt users.json shows a banner, not a 500.
func (us *usersState) handleUsersPage(s *Server) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := usersPageData{}
		list, err := users.Load(us.usersPath)
		if err != nil {
			data.LoadErr = err.Error()
		} else {
			data.Users = rowsFor(list)
		}
		s.renderPage(w, "users.html", data)
	}
}

// handleUsersList serves GET /api/users: the records (secret names, no
// values) with each bot's invite URL.
func (us *usersState) handleUsersList(w http.ResponseWriter, r *http.Request) {
	list, err := users.Load(us.usersPath)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rows := rowsFor(list)
	if rows == nil {
		rows = []userRow{}
	}
	respondJSON(w, rows)
}

// usersAddRequest is the POST /api/users body. Token travels here and
// only here: it is written to the secrets store and dropped. Never log
// it, never echo it, never put it in a URL.
type usersAddRequest struct {
	DisplayName   string `json:"display_name"`
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	ClientID      string `json:"client_id"`
	DiscordUserID string `json:"discord_user_id"`
	Token         string `json:"token"`
}

// handleUsersAdd serves POST /api/users: the wizard's submit. It stores
// the token under `discord-bot-<id>` and appends the user record in one
// go; a record that fails validation writes nothing (the token is only
// stored after the record validates), and a store write that fails after
// the record save is rolled back so no orphan secret is left behind.
func (us *usersState) handleUsersAdd(w http.ResponseWriter, r *http.Request) {
	var req usersAddRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "bad request body", http.StatusBadRequest)
		return
	}
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.ID = strings.TrimSpace(req.ID)
	req.ClientID = strings.TrimSpace(req.ClientID)
	req.DiscordUserID = strings.TrimSpace(req.DiscordUserID)
	req.Token = strings.TrimSpace(req.Token)

	if req.DisplayName == "" || len(req.DisplayName) > 64 {
		http.Error(w, "display name required (1-64 chars)", http.StatusBadRequest)
		return
	}
	if req.Kind != users.KindHuman && req.Kind != users.KindAgent {
		http.Error(w, "kind must be \"human\" or \"agent\"", http.StatusBadRequest)
		return
	}
	if req.ID == "" {
		req.ID = slugify(req.DisplayName)
	}
	if !discordIDRe.MatchString(req.ClientID) {
		http.Error(w, "application (client) id must be the digits from the Developer Portal", http.StatusBadRequest)
		return
	}
	if !discordIDRe.MatchString(req.DiscordUserID) {
		http.Error(w, "Discord user id must be the digits from Developer Mode > Copy User ID", http.StatusBadRequest)
		return
	}
	if req.Token == "" {
		http.Error(w, "bot token required", http.StatusBadRequest)
		return
	}

	secretName := secretNameFor(req.ID)
	if err := secrets.ValidateName(secretName); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	list, err := users.Load(us.usersPath)
	if err != nil {
		http.Error(w, "users store unreadable, not touching it: "+err.Error(), http.StatusInternalServerError)
		return
	}
	rec := users.User{
		ID:            req.ID,
		DisplayName:   req.DisplayName,
		Kind:          req.Kind,
		Role:          users.RoleMember, // the owner record already exists; this flow adds people to it
		DiscordUserID: req.DiscordUserID,
		Bot: &users.Bot{
			ClientID: req.ClientID,
			Secret:   secretName,
		},
	}
	newList, err := users.Add(list, rec)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Token to the store first, then the record that names it: a record
	// without its secret is skipped by the hub (logged), while a secret
	// without a record is at worst an orphan the owner can remove on the
	// secrets page. A failed save deletes the secret again.
	if err := us.store.Put(secretName, req.Token); err != nil {
		http.Error(w, "secrets store: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if err := users.Save(us.usersPath, newList); err != nil {
		if derr := us.store.Delete(secretName); derr != nil {
			log.Printf("dashboard: users: rollback of secret %s failed: %v", secretName, derr)
		}
		http.Error(w, "users store: "+err.Error(), http.StatusInternalServerError)
		return
	}
	req.Token = "" // drop the value from memory as early as the handler allows

	log.Printf("dashboard: users: added %q (%s), bot secret %s", rec.ID, rec.Kind, secretName)
	respondJSON(w, map[string]any{
		"ok":              true,
		"id":              rec.ID,
		"display_name":    rec.DisplayName,
		"kind":            rec.Kind,
		"client_id":       rec.Bot.ClientID,
		"discord_user_id": rec.DiscordUserID,
		"secret":          secretName,
		"invite_url":      botInviteURL(rec.Bot.ClientID),
	})
}

// slugify derives a user id from a display name: lowercase, runs of
// anything non-alphanumeric become single dashes, trimmed, capped at the
// 24-char id rule. An empty result means the caller must type an id.
func slugify(name string) string {
	var b strings.Builder
	pending := false // a run of separators emits at most one dash
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if pending && b.Len() > 0 {
				b.WriteByte('-')
			}
			pending = false
			b.WriteRune(r)
		} else {
			pending = true
		}
	}
	out := b.String()
	if len(out) > 24 {
		out = strings.Trim(out[:24], "-")
	}
	return out
}

// usersTestResponse is what POST /api/users/{id}/test reports. It carries
// no token and no secret value — only the online state and, when the
// probe succeeded, the bot's public profile fields.
type usersTestResponse struct {
	Online     bool   `json:"online"`
	Username   string `json:"username,omitempty"`
	GlobalName string `json:"global_name,omitempty"`
	DiscordID  string `json:"discord_id,omitempty"`
	Status     int    `json:"status,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// handleUsersTest serves POST /api/users/{id}/test: read the user's bot
// token from the secrets store and probe the Discord API with it
// (GET /users/@me, Authorization: Bot <token>). 200 from Discord means
// the credentials are live — the bot itself is started by the mu-5 hub
// in jarvis-chat within 30 s of the record being written. Any failure
// reports online:false with a reason; the token is never logged or
// returned.
func (us *usersState) handleUsersTest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	list, err := users.Load(us.usersPath)
	if err != nil {
		http.Error(w, "users store unreadable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	u, ok := users.Get(list, id)
	if !ok {
		http.Error(w, "no user "+id, http.StatusNotFound)
		return
	}
	if u.Bot == nil || u.Bot.Secret == "" {
		respondJSON(w, usersTestResponse{Online: false, Reason: "user has no bot secret"})
		return
	}
	token, err := us.store.Get(u.Bot.Secret)
	if err != nil {
		respondJSON(w, usersTestResponse{Online: false, Reason: "secret " + u.Bot.Secret + " not found in the store"})
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, us.apiBase+"/users/@me", nil)
	if err != nil {
		respondJSON(w, usersTestResponse{Online: false, Reason: "bad request: " + err.Error()})
		return
	}
	req.Header.Set("Authorization", "Bot "+token)
	client := &http.Client{Timeout: botTestTimeout}
	resp, err := client.Do(req)
	if err != nil {
		// err.Error() carries the URL and the dial failure — never the
		// token, which travels only in the header.
		respondJSON(w, usersTestResponse{Online: false, Reason: "Discord API unreachable: " + err.Error()})
		return
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))

	if resp.StatusCode == http.StatusOK {
		var prof struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
		}
		if err := json.Unmarshal(body, &prof); err == nil && prof.ID != "" {
			log.Printf("dashboard: users: test %s online as %s", id, prof.Username)
			respondJSON(w, usersTestResponse{
				Online: true, Username: prof.Username, GlobalName: prof.GlobalName, DiscordID: prof.ID,
			})
			return
		}
		respondJSON(w, usersTestResponse{Online: false, Status: resp.StatusCode, Reason: "Discord answered 200 with an unreadable profile"})
		return
	}
	// Non-200: Discord's error body is {"message": ..., "code": ...} and
	// carries no credentials; surface the message so the owner sees why
	// (401 = wrong/reset token, 403 = app not approved, ...).
	var derr struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &derr) == nil && derr.Message != "" {
		respondJSON(w, usersTestResponse{Online: false, Status: resp.StatusCode, Reason: derr.Message})
		return
	}
	respondJSON(w, usersTestResponse{Online: false, Status: resp.StatusCode, Reason: fmt.Sprintf("Discord answered %d", resp.StatusCode)})
}
