// Channels: the message board's human panel (plg-18,
// docs/work-board/plugins-plan.md). The board's read model is
// internal/msgboard — Redis streams for the posts, a presence hash and
// the claims hashes; the single writer of both the streams and the JSONL
// log is the message-board plugin (plg-15), so this file only reads.
// The one write it does make is a board event on the bus (an owner
// posting, a claim release), which the plugin consumes and appends.
package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/msgboard"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/queue"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/settings"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

// messageBoardPluginID is the settings key of the message-board plugin
// (internal/plugins/messageboard.ID); the page is read-only while the
// plugin is off, because the plugin is the board's one writer.
const messageBoardPluginID = "message-board"

// The claims hashes, mirrored from internal/msgboard/claims.go (its key
// builders are unexported). Read-only here: the page shows them and the
// release endpoint goes through msgboard.Board.Release.
const (
	boardClaimsPrefix       = "jarvis:board:claims:"
	boardClaimsExpiryPrefix = "jarvis:board:claims-expiry:"
)

// boardEvents is what the owner-only writes put on the bus. The server's
// implementation publishes through RabbitMQ; the tests install a stub.
type boardEvents interface {
	PublishEvent(ctx context.Context, ev queue.Event) error
}

// serverBoardEvents publishes board events through the server's
// RabbitMQ connection with a dedicated event publisher (the exchange
// declare is idempotent, so a publisher per owner action is fine — these
// are human-paced).
type serverBoardEvents struct{ s *Server }

func (e serverBoardEvents) PublishEvent(ctx context.Context, ev queue.Event) error {
	conn := e.s.rabbit()
	if conn == nil {
		return errors.New("rabbitmq is not connected")
	}
	pub, err := queue.NewEventPublisher(conn, queue.SourceBoard)
	if err != nil {
		return err
	}
	return pub.Publish(ctx, ev)
}

func (s *Server) boardPublisher() boardEvents {
	if s.boardEvents != nil {
		return s.boardEvents
	}
	return serverBoardEvents{s}
}

// messageBoardEnabled reports the plugin's on/off switch from
// <dataDir>/settings.json. The manifest default is false, so an unset
// switch (or an unreadable file) reads as off.
func (s *Server) messageBoardEnabled() bool {
	st, err := settings.Load(s.settingsPath)
	if err != nil {
		return false
	}
	pc, ok := st.Plugins[messageBoardPluginID]
	if !ok || pc.Enabled == nil {
		return false
	}
	return *pc.Enabled
}

// channelSummary is one row of GET /api/channels and of the page's
// initial render: the channel, its last activity, and how live it looks.
type channelSummary struct {
	Name    string `json:"name"`
	Last    string `json:"last"`     // RFC3339, the activity index score
	Members int64  `json:"members"`  // identities in the joined set
	Present int    `json:"present"`  // identities online now (30s window)
	Claims  int64  `json:"claims"`   // live claim paths on the channel
}

// claimInfo is one claim as the page and the detail API show it.
type claimInfo struct {
	Path    string `json:"path"`
	Job     string `json:"job"`
	Expires string `json:"expires"` // RFC3339, "" when the hash has none
}

// validChannelName accepts only what the board's key layout allows:
// lowercase letters, digits and dashes.
func validChannelName(ch string) bool {
	if ch == "" || len(ch) > 60 {
		return false
	}
	for _, c := range ch {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// channelDetailView is the page's first paint of one channel: the same
// payload as the detail API, with the posts as link-bearing view rows.
type channelDetailView struct {
	Channel string         `json:"channel"`
	Posts   []postView     `json:"posts"`
	Cursor  string         `json:"cursor"`
	Present []string       `json:"present"`
	Claims  []claimInfo    `json:"claims"`
}

// postView is a board post plus the LAN links the page renders with it:
// the job page for the post's job, and the Plane browse URL when the
// post's path is a Plane ref (PLG-3). Plane links use the box's LAN
// address, never localhost (the owner's standing rule).
type postView struct {
	msgboard.Post
	JobLink  string `json:"job_link,omitempty"`
	PlaneURL string `json:"plane_url,omitempty"`
}

const planeBrowsePrefix = "http://111.1.2.222:8088/jarvis/browse/"

func postViews(posts []msgboard.Post) []postView {
	out := make([]postView, 0, len(posts))
	for _, p := range posts {
		v := postView{Post: p}
		if p.Job != "" {
			v.JobLink = "/jobs/" + p.Job
		}
		if isPlaneRef(p.Path) {
			v.PlaneURL = planeBrowsePrefix + p.Path
		}
		out = append(out, v)
	}
	return out
}

// isPlaneRef reports whether s is a Plane issue ref like PLG-3 or ELR-80.
func isPlaneRef(s string) bool {
	if s == "" {
		return false
	}
	dash := strings.IndexByte(s, '-')
	if dash <= 0 || dash == len(s)-1 {
		return false
	}
	for _, c := range s[:dash] {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	for _, c := range s[dash+1:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// handleChannelsPage renders /channels: the board's human panel. The
// first paint is server-rendered (channels, the selected channel's
// posts, presence and claims); the page's script then polls
// /api/channels/{ch}?after= every 3 s for new posts.
func (s *Server) handleChannelsPage(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{
		"PluginEnabled": s.messageBoardEnabled(),
		"HasBoard":      s.board != nil,
		"IsOwner":       s.viewer(r).Role == users.RoleOwner,
		"Channels":      []channelSummary{},
		"Selected":      channelDetailView{},
	}
	if s.board != nil {
		if chans, err := s.channelSummaries(nil); err == nil {
			data["Channels"] = chans
		}
		// The selected channel (—channel=x or the first one) gets its
		// posts, presence and claims rendered into the first paint.
		ch := r.URL.Query().Get("ch")
		if ch == "" && len(data["Channels"].([]channelSummary)) > 0 {
			ch = data["Channels"].([]channelSummary)[0].Name
		}
		if ch != "" {
			if detail, err := s.channelDetail(ch, "", 0); err == nil {
				data["Selected"] = channelDetailView{
					Channel: detail.Channel,
					Cursor:  detail.Cursor,
					Present: detail.Present,
					Claims:  detail.Claims,
					Posts:   postViews(detail.Posts),
				}
			}
		}
	}
	if err := s.tmpl.ExecuteTemplate(w, "channels.html", data); err != nil {
		http.Error(w, "render error", http.StatusInternalServerError)
		return
	}
}

// channelSummaries lists the channels by last activity, most recent
// first, each with its present members and live claim count. after (when
// set) keeps only channels active after that time — the list endpoint's
// polling cursor.
func (s *Server) channelSummaries(after *time.Time) ([]channelSummary, error) {
	infos, err := s.board.Channels()
	if err != nil {
		return nil, err
	}
	out := make([]channelSummary, 0, len(infos))
	for _, info := range infos {
		if after != nil && !info.Last.After(*after) {
			continue
		}
		if len(out) >= 100 {
			break
		}
		row := channelSummary{
			Name:    info.Name,
			Last:    info.Last.UTC().Format(time.RFC3339),
			Members: info.Members,
		}
		if who, err := s.board.Who(info.Name); err == nil {
			row.Present = len(who)
		}
		if n, err := s.redis.HLen(context.Background(), boardClaimsPrefix+info.Name).Result(); err == nil {
			row.Claims = n
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Last > out[j].Last })
	return out, nil
}

// channelDetail is one channel's polling payload: the posts after the
// cursor, the next cursor, who is present and the live claims.
type channelDetail struct {
	Channel string        `json:"channel"`
	Posts   []msgboard.Post `json:"posts"`
	Cursor  string        `json:"cursor"`
	Present []string      `json:"present"`
	Claims  []claimInfo   `json:"claims"`
}

func (s *Server) channelDetail(ch, after string, limit int) (channelDetail, error) {
	d := channelDetail{Channel: ch, Posts: []msgboard.Post{}, Present: []string{}, Claims: []claimInfo{}}
	posts, cursor, err := s.board.Read(ch, after, limit)
	if err != nil {
		return d, err
	}
	d.Posts = posts
	d.Cursor = cursor
	if who, err := s.board.Who(ch); err == nil {
		d.Present = who
	}
	d.Claims = s.claimsOf(ch)
	return d, nil
}

// claimsOf reads the channel's claim hash (path → job) and its expiry
// hash. An unreadable hash renders as no claims, not an error: the page
// still shows the posts.
func (s *Server) claimsOf(ch string) []claimInfo {
	ctx := context.Background()
	holders, err := s.redis.HGetAll(ctx, boardClaimsPrefix+ch).Result()
	if err != nil {
		return nil
	}
	expiries, err := s.redis.HGetAll(ctx, boardClaimsExpiryPrefix+ch).Result()
	if err != nil {
		expiries = nil
	}
	out := make([]claimInfo, 0, len(holders))
	for path, job := range holders {
		ci := claimInfo{Path: path, Job: job}
		if ns, perr := strconv.ParseInt(expiries[path], 10, 64); perr == nil {
			ci.Expires = time.Unix(0, ns).UTC().Format(time.RFC3339)
		}
		out = append(out, ci)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// handleChannelsList serves GET /api/channels?after=<ts>: the channels
// by last post, most recent first. after is an RFC3339 timestamp or unix
// seconds; channels whose last activity is not after it are left out, so
// a poller only re-renders what moved.
func (s *Server) handleChannelsList(w http.ResponseWriter, r *http.Request) {
	if s.board == nil || s.redis == nil {
		respondJSONStatus(w, map[string]any{"error": "board unavailable (redis)"}, http.StatusServiceUnavailable)
		return
	}
	var after *time.Time
	if v := r.URL.Query().Get("after"); v != "" {
		t, err := parseAfter(v)
		if err != nil {
			respondJSONStatus(w, map[string]any{"error": "bad after: " + err.Error()}, http.StatusBadRequest)
			return
		}
		after = &t
	}
	chans, err := s.channelSummaries(after)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	respondJSON(w, map[string]any{
		"channels":       chans,
		"plugin_enabled": s.messageBoardEnabled(),
	})
}

// parseAfter reads the list endpoint's cursor: RFC3339 or unix seconds.
func parseAfter(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	if ns, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(ns, 0), nil
	}
	return time.Time{}, fmt.Errorf("want RFC3339 or unix seconds, got %q", v)
}

// handleChannelDetail serves GET /api/channels/{ch}?after=<streamID>:
// the posts after the cursor plus the next cursor, the present members
// and the claims tied to this channel. after is a Redis stream id ("" or
// "-" reads from the beginning).
func (s *Server) handleChannelDetail(w http.ResponseWriter, r *http.Request) {
	if s.board == nil || s.redis == nil {
		respondJSONStatus(w, map[string]any{"error": "board unavailable (redis)"}, http.StatusServiceUnavailable)
		return
	}
	ch := r.PathValue("ch")
	if !validChannelName(ch) {
		respondJSONStatus(w, map[string]any{"error": "bad channel name"}, http.StatusBadRequest)
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 200 {
			respondJSONStatus(w, map[string]any{"error": "bad limit"}, http.StatusBadRequest)
			return
		}
		limit = n
	}
	detail, err := s.channelDetail(ch, r.URL.Query().Get("after"), limit)
	if err != nil {
		respondJSONStatus(w, map[string]any{"error": err.Error()}, http.StatusInternalServerError)
		return
	}
	respondJSON(w, detail)
}

// handleChannelPost serves POST /api/channels/{ch}/posts (owner only,
// gated at the route): {"text","to","kind"} goes onto the bus as a
// board.<ch>.post event with the owner as the author — the message-board
// plugin consumes it and appends the post (it is the board's one writer,
// so the dashboard never appends directly). While the plugin is off the
// post would go nowhere: 409.
func (s *Server) handleChannelPost(w http.ResponseWriter, r *http.Request) {
	if s.board == nil || s.redis == nil {
		respondJSONStatus(w, map[string]any{"error": "board unavailable (redis)"}, http.StatusServiceUnavailable)
		return
	}
	ch := r.PathValue("ch")
	if !validChannelName(ch) {
		respondJSONStatus(w, map[string]any{"error": "bad channel name"}, http.StatusBadRequest)
		return
	}
	if !s.messageBoardEnabled() {
		respondJSONStatus(w, map[string]any{"error": "message-board plugin is off (/settings)"}, http.StatusConflict)
		return
	}
	var body struct {
		Text string `json:"text"`
		To   string `json:"to"`
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		respondJSONStatus(w, map[string]any{"error": "bad JSON body: " + err.Error()}, http.StatusBadRequest)
		return
	}
	body.Text = strings.TrimSpace(body.Text)
	if body.Text == "" {
		respondJSONStatus(w, map[string]any{"error": "text is required"}, http.StatusBadRequest)
		return
	}
	if body.Kind == "" {
		body.Kind = "post"
	}
	// The author: the logged-in owner (the LAN bypass injects nathan).
	from := s.viewer(r).ID
	if from == "" {
		from = users.DefaultOwner
	}
	ev := queue.BoardEvent(ch, "post", map[string]any{
		"from": from,
		"text": body.Text,
		"to":   body.To,
		"kind": body.Kind,
		"job":  "",
	})
	if err := s.boardPublisher().PublishEvent(r.Context(), ev); err != nil {
		respondJSONStatus(w, map[string]any{"error": "publish: " + err.Error()}, http.StatusBadGateway)
		return
	}
	respondJSON(w, map[string]any{"published": true, "event": ev.RoutingKey()})
}

// handleClaimRelease serves DELETE /api/claims?channel=<ch>&job=<job>
// (owner only): releases the holder's claims on the channel through
// msgboard, then publishes board.<ch>.release so the board shows who let
// go. A publish failure does not un-release: the response says so.
func (s *Server) handleClaimRelease(w http.ResponseWriter, r *http.Request) {
	if s.board == nil || s.redis == nil {
		respondJSONStatus(w, map[string]any{"error": "board unavailable (redis)"}, http.StatusServiceUnavailable)
		return
	}
	ch := r.URL.Query().Get("channel")
	job := r.URL.Query().Get("job")
	if !validChannelName(ch) || job == "" {
		respondJSONStatus(w, map[string]any{"error": "channel and job are required"}, http.StatusBadRequest)
		return
	}
	if err := s.board.Release(ch, job); err != nil {
		respondJSONStatus(w, map[string]any{"error": "release: " + err.Error()}, http.StatusInternalServerError)
		return
	}
	resp := map[string]any{"released": true}
	by := s.viewer(r).ID
	if by == "" {
		by = users.DefaultOwner
	}
	ev := queue.BoardEvent(ch, "release", map[string]any{"by": by, "job": job})
	if err := s.boardPublisher().PublishEvent(r.Context(), ev); err != nil {
		resp["published"] = false
		resp["publish_error"] = err.Error()
	} else {
		resp["published"] = true
		resp["event"] = ev.RoutingKey()
	}
	respondJSON(w, resp)
}