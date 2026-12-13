package dashboard

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// newUsersTestServer is newTestServer with the users store pointed at a
// temp file, so no test ever touches the real users.json or secrets dir.
func newUsersTestServer(t *testing.T) *Server {
	t.Helper()
	t.Setenv("JARVIS_USERS_FILE", filepath.Join(t.TempDir(), "users.json"))
	return newTestServer(t)
}

func usersAddBody(id, token string) string {
	return `{"display_name":"` + id + `","kind":"human","id":"` + id +
		`","client_id":"123456789012345678","discord_user_id":"234567890123456789","token":"` + token + `"}`
}

// secretFile returns the path of a stored secret's value file.
func secretFile(t *testing.T, s *Server, name string) string {
	t.Helper()
	return filepath.Join(s.users.store.Root(), name)
}

func TestUsersPage(t *testing.T) {
	s := newUsersTestServer(t)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/users", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{
		`type="password"`,                     // the token field is a password input
		"discord.com/developers/applications", // the portal checklist link
		"MESSAGE CONTENT INTENT",              // what to tick
		"Add a user",                          // the wizard
		`class="sitenav"`,                     // the shared topnav
		`href="/users"`,                       // and its own active link target
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	// With no users.json yet the store renders the default owner (Nathan),
	// not an error and not an empty list.
	if !strings.Contains(body, "Nathan") || !strings.Contains(body, "owner") {
		t.Error("page missing the default owner row")
	}
}

func TestUsersPageCorruptStore(t *testing.T) {
	s := newUsersTestServer(t)
	if err := os.WriteFile(s.users.usersPath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/users", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want a banner not a 500", w.Code)
	}
	if !strings.Contains(w.Body.String(), "users.json unreadable") {
		t.Error("page missing the corrupt-store banner")
	}
}

func TestUsersAddHappyPath(t *testing.T) {
	s := newUsersTestServer(t)
	const token = "ot-token-value-abc123" // stands in for a real bot token

	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users",
		strings.NewReader(usersAddBody("mia", token))))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["ok"] != true || resp["id"] != "mia" {
		t.Fatalf("response = %v", resp)
	}
	if want := "https://discord.com/oauth2/authorize?client_id=123456789012345678&scope=bot&permissions=68608"; resp["invite_url"] != want {
		t.Errorf("invite_url = %v, want %s", resp["invite_url"], want)
	}
	if resp["secret"] != "discord-bot-mia" {
		t.Errorf("secret = %v", resp["secret"])
	}
	// The token never comes back: not in the response, not under any key.
	if strings.Contains(w.Body.String(), token) {
		t.Error("response echoes the token")
	}

	// The record is in users.json with the secret name, no token value.
	list, err := users.Load(s.users.usersPath)
	if err != nil {
		t.Fatal(err)
	}
	u, ok := users.Get(list, "mia")
	if !ok {
		t.Fatalf("mia not in store: %+v", list)
	}
	if u.Role != users.RoleMember || u.Kind != users.KindHuman {
		t.Errorf("record = %+v", u)
	}
	if u.Bot == nil || u.Bot.Secret != "discord-bot-mia" || u.Bot.ClientID != "123456789012345678" {
		t.Errorf("bot = %+v", u.Bot)
	}
	if u.DiscordUserID != "234567890123456789" || u.Priority != 50 {
		t.Errorf("record = %+v", u)
	}
	raw, err := os.ReadFile(s.users.usersPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), token) {
		t.Error("users.json contains the token value")
	}

	// The token is in the secrets store under the documented name.
	got, err := s.users.store.Get("discord-bot-mia")
	if err != nil {
		t.Fatal(err)
	}
	if got != token {
		t.Error("stored secret is not the token")
	}
	if _, err := os.Stat(secretFile(t, s, "discord-bot-mia")); err != nil {
		t.Errorf("secret file missing: %v", err)
	}
}

func TestUsersAddDerivesSlug(t *testing.T) {
	s := newUsersTestServer(t)
	body := `{"display_name":"Jarvis Friend!","kind":"agent","client_id":"999888777666555444","discord_user_id":"111222333444555666","token":"tok"}`
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["id"] != "jarvis-friend" {
		t.Errorf("id = %v, want jarvis-friend", resp["id"])
	}
}

func TestUsersAddValidation(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string // substring of the error response
	}{
		{"missing token", `{"display_name":"x","kind":"human","id":"x1","client_id":"123456789012345678","discord_user_id":"234567890123456789","token":""}`, "token required"},
		{"bad kind", `{"display_name":"x","kind":"bot","id":"x1","client_id":"123456789012345678","discord_user_id":"234567890123456789","token":"t"}`, "kind"},
		{"bad client id", `{"display_name":"x","kind":"human","id":"x1","client_id":"not-digits","discord_user_id":"234567890123456789","token":"t"}`, "client"},
		{"bad user id", `{"display_name":"x","kind":"human","id":"x1","client_id":"123456789012345678","discord_user_id":"abc","token":"t"}`, "Discord user id"},
		{"duplicate id", usersAddBody("mia", "t"), "already exists"},
		{"bad slug", `{"display_name":"x","kind":"human","id":"Bad Slug!","client_id":"123456789012345678","discord_user_id":"234567890123456789","token":"t"}`, "bad secret name"},
	}
	s := newUsersTestServer(t)
	// One good user first, so "duplicate id" has something to collide with.
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users", strings.NewReader(usersAddBody("mia", "t"))))
	if w.Code != http.StatusOK {
		t.Fatalf("setup status = %d", w.Code)
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users", strings.NewReader(c.body)))
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), c.want) {
				t.Errorf("error %q missing %q", w.Body.String(), c.want)
			}
		})
	}
	// Every rejected request left the store alone: still exactly the one
	// user from setup, and no stray secret files.
	list, err := users.Load(s.users.usersPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 { // default owner + mia
		t.Errorf("store has %d records, want 2: %+v", len(list), list)
	}
	entries, err := os.ReadDir(s.users.store.Root())
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "discord-bot-mia" {
		t.Errorf("secret store = %v, want only discord-bot-mia", entries)
	}
}

func TestUsersAddUnreadableStore(t *testing.T) {
	s := newUsersTestServer(t)
	if err := os.WriteFile(s.users.usersPath, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users",
		strings.NewReader(usersAddBody("mia", "tokval"))))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "unreadable") {
		t.Errorf("error = %q", w.Body.String())
	}
	// Nothing was written anywhere: no secret, file untouched.
	if _, err := os.Stat(secretFile(t, s, "discord-bot-mia")); err == nil {
		t.Error("secret written despite unreadable users store")
	}
	raw, _ := os.ReadFile(s.users.usersPath)
	if string(raw) != "{not json" {
		t.Error("users.json was modified")
	}
}

func TestUsersTestEndpoint(t *testing.T) {
	var gotAuth string
	var gotPath string
	discord := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		switch r.Header.Get("Authorization") {
		case "Bot good-token":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"333444555666777888","username":"miabot","global_name":"Mia Bot"}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"message":"Invalid Token","code":0}`))
		}
	}))
	defer discord.Close()

	s := newUsersTestServer(t)
	s.users.apiBase = discord.URL
	bo := `{"display_name":"bo","kind":"human","id":"bo","client_id":"123456789012345678","discord_user_id":"987654321098765432","token":"bad-token"}`
	for _, body := range []string{usersAddBody("mia", "good-token"), bo} {
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("setup status = %d: %s", w.Code, w.Body.String())
		}
	}

	// Online: the probe carried the Bot header to /users/@me and the
	// response has the public profile, never the token.
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users/mia/test", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	if gotPath != "/users/@me" {
		t.Errorf("probed %s", gotPath)
	}
	if gotAuth != "Bot good-token" {
		t.Errorf("auth header = %q", gotAuth)
	}
	var resp usersTestResponse
	json.Unmarshal(w.Body.Bytes(), &resp)
	if !resp.Online || resp.Username != "miabot" || resp.GlobalName != "Mia Bot" || resp.DiscordID != "333444555666777888" {
		t.Errorf("response = %+v", resp)
	}
	if strings.Contains(w.Body.String(), "good-token") {
		t.Error("response echoes the token")
	}

	// Offline: Discord says the token is invalid.
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users/bo/test", nil))
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Online || resp.Status != http.StatusUnauthorized || !strings.Contains(resp.Reason, "Invalid Token") {
		t.Errorf("response = %+v", resp)
	}

	// Unknown user: 404.
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users/nosuch/test", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d", w.Code)
	}

	// A record without a bot secret reports offline, not an error.
	list, err := users.Load(s.users.usersPath)
	if err != nil {
		t.Fatal(err)
	}
	list, err = users.Update(list, "mia", func(u *users.User) { u.Bot = nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := users.Save(s.users.usersPath, list); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users/mia/test", nil))
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.Online || !strings.Contains(resp.Reason, "no bot secret") {
		t.Errorf("response = %+v", resp)
	}
}

func TestUsersList(t *testing.T) {
	s := newUsersTestServer(t)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("POST", "/api/users",
		strings.NewReader(usersAddBody("mia", "secret-token-value"))))
	if w.Code != http.StatusOK {
		t.Fatalf("setup status = %d", w.Code)
	}

	w = httptest.NewRecorder()
	s.routes().ServeHTTP(w, httptest.NewRequest("GET", "/api/users", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "secret-token-value") {
		t.Error("list leaks the token value")
	}
	var rows []userRow
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	var mia *userRow
	for i := range rows {
		if rows[i].ID == "mia" {
			mia = &rows[i]
		}
	}
	if mia == nil {
		t.Fatalf("mia not listed: %+v", rows)
	}
	if mia.BotSecret != "discord-bot-mia" || mia.InviteURL == "" || mia.Role != "member" {
		t.Errorf("row = %+v", mia)
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Mia":                           "mia",
		"Jarvis Friend":                 "jarvis-friend",
		"  Ada  Lovelace ":              "ada-lovelace",
		"bot42":                         "bot42",
		"!!!":                           "",
		"a-very-long-display-name-here": "a-very-long-display-name", // capped at 24 chars
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}
