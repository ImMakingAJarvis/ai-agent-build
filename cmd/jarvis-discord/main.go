// jarvis-discord lets scripts and the bootstrap agent reach the owner on
// Discord.
//
//	jarvis-discord notify <message>          send a message (stdin if no args)
//	jarvis-discord notify --item AAB-4 <msg> send the message with the Plane
//	                                       board link for the item appended
//	jarvis-discord ask [flags] <question>    send a question, print the answer
//	jarvis-discord image <path> [caption]    send a local image file as an
//	                                       attachment (art service output)
//
// ask flags:
//
//	-choices "yes,no"   show buttons; a typed reply is accepted too
//	-timeout 2h         give up after this long (exit 3); default waits forever
//
// notify flags:
//
//	-item <ref>  Plane work item (UUID, display id like AAB-43, or bare
//	            sequence) whose board link is appended on its own line. A
//	            prefixed id (T2I-3) selects its project by identifier.
//
// Config comes from DISCORD_BOT_TOKEN and DISCORD_OWNER_ID, or from the file
// named by JARVIS_DISCORD_ENV (default ~/.config/jarvis/discord.env) holding
// the same KEY=value lines.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/chat"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/plane"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/secrets"
	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const usage = `usage:
  jarvis-discord notify [--item AAB-43] <message>
  jarvis-discord ask [-choices a,b,c] [-timeout 2h] <question>
  jarvis-discord image <path> [caption...]
  jarvis-discord watch
  jarvis-discord parrot <channelID> <messageID>`

func main() {
	if len(os.Args) < 2 {
		fail(usage)
	}
	loadEnvFile()

	// Default JARVIS_CONF to ~/.config/jarvis, like jarvis-chat and
	// jarvis-jobs: in production the variable is unset, and without the
	// default the pause-signal (talk-to-the-worker pause) is never written.
	conf := os.Getenv("JARVIS_CONF")
	if conf == "" {
		if home, err := os.UserHomeDir(); err == nil {
			conf = filepath.Join(home, ".config", "jarvis")
		}
	}
	signalFile := ""
	if conf != "" {
		signalFile = conf + "/pause-signal"
	}
	// mu-5 (docs/multi-user.md §3/§4): route through the owner's own bot.
	// Identity: -owner <id> flag, else $JARVIS_USER (exported into every
	// round by agentjob.Run), else the default owner. A user whose record
	// carries a bot.secret DMs through that bot; everyone else (and any
	// failure to read the secret) falls back to the legacy env bot.
	d, err := resolveBot(signalFile)
	if err != nil {
		fail(err.Error())
	}
	defer d.Close()

	ctx := context.Background()
	switch os.Args[1] {
	case "watch":
		// Keep the gateway open so onMessage fires for every incoming
		// DM. When there's no pending Ask, onMessage writes the signal
		// file to pause the running job.
		if err := d.Listen(); err != nil {
			fail(err.Error())
		}
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
		select {
		case <-sig:
		case <-time.After(24 * time.Hour):
		}

	case "parrot":
		if len(os.Args) != 4 {
			fail("usage: jarvis-discord parrot <channelID> <messageID>")
		}
		if err := d.ReactRainbowParrot(ctx, os.Args[2], os.Args[3]); err != nil {
			fail(err.Error())
		}

	case "image":
		// jarvis-discord image <path> [caption...] — send a local image
		// file (art service output) as an attachment in the owner DM.
		if len(os.Args) < 3 {
			fail("usage: jarvis-discord image <path> [caption]")
		}
		path := os.Args[2]
		caption := strings.Join(os.Args[3:], " ")
		if _, err := os.Stat(path); err != nil {
			fail(fmt.Sprintf("cannot read %s: %v", path, err))
		}
		if err := d.SendImage(ctx, caption, path); err != nil {
			fail(err.Error())
		}
		fmt.Println("sent " + filepath.Base(path))

	case "notify":
		fs := flag.NewFlagSet("notify", flag.ExitOnError)
		item := fs.String("item", "", "Plane work item whose board link is appended")
		fs.Parse(os.Args[2:])
		args := fs.Args()
		for _, a := range args {
			if a == "-item" || a == "--item" {
				fail("--item must come before the message, e.g.\n  jarvis-discord notify --item AAB-43 <message>")
			}
		}
		text := message(args)
		if *item != "" {
			link, err := boardItemLink(ctx, *item)
			if err != nil {
				fail(err.Error())
			}
			text = text + "\n" + link
		}
		if err := d.Notify(ctx, text); err != nil {
			fail(err.Error())
		}

	case "ask":
		fs := flag.NewFlagSet("ask", flag.ExitOnError)
		choices := fs.String("choices", "", "comma-separated button labels")
		timeout := fs.Duration("timeout", 0, "give up after this long (0 = wait forever)")
		fs.Parse(os.Args[2:])

		if *timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, *timeout)
			defer cancel()
		}
		var opts []string
		if *choices != "" {
			opts = strings.Split(*choices, ",")
		}

		// Write marker so jarvis-chat skips messages while checkpoint is open.
		markerCleanup, err := writeAskOpenMarker()
		if err != nil {
			fail(err.Error())
		}

		// On signal, clean up marker and exit.
		if markerCleanup != nil {
			sig := make(chan os.Signal, 1)
			signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
			go func() {
				<-sig
				markerCleanup()
				os.Exit(1)
			}()
		}

		answer, err := d.Ask(ctx, message(fs.Args()), opts)
		if markerCleanup != nil {
			markerCleanup()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(os.Stderr, "no answer before timeout")
			os.Exit(3)
		}
		if err != nil {
			fail(err.Error())
		}
		fmt.Println(answer)

	default:
		fail(usage)
	}
}

// boardItemLink resolves a Plane work item to its browser URL (P6: status
// messages carry the board link). Config comes from the PLANE_* environment
// or the daemon env file, like jarvis-board.
func boardItemLink(ctx context.Context, ref string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c, err := plane.FromEnv()
	if err != nil {
		return "", err
	}
	project := strings.TrimSpace(os.Getenv("PLANE_PROJECT"))
	if project == "" {
		project = "AAB"
	}
	p, itemRef, err := plane.ResolveItemRef(ctx, c, project, ref)
	if err != nil {
		return "", err
	}
	wi, err := plane.WorkItemByRef(ctx, c, p.ID, itemRef)
	if err != nil {
		return "", err
	}
	return c.ItemLink(p, wi), nil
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

// loadEnvFile fills in unset variables from the env file, if it exists.
func loadEnvFile() {
	path := os.Getenv("JARVIS_DISCORD_ENV")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".config", "jarvis", "discord.env")
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		k, v, ok := strings.Cut(line, "=")
		k = strings.TrimSpace(k)
		if !ok || strings.HasPrefix(line, "#") || os.Getenv(k) != "" {
			continue
		}
		os.Setenv(k, strings.Trim(strings.TrimSpace(v), `"'`))
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "jarvis-discord:", msg)
	os.Exit(1)
}

// writeAskOpenMarker writes the ask-open marker file so jarvis-chat knows a
// checkpoint question is pending. Returns a cleanup function (or nil when
// JARVIS_CONF is not set).
func writeAskOpenMarker() (cleanup func(), err error) {
	conf := os.Getenv("JARVIS_CONF")
	if conf == "" {
		return nil, nil
	}
	path := filepath.Join(conf, "ask-open")
	if err := os.WriteFile(path, []byte("checkpoint question open"), 0o644); err != nil {
		return nil, err
	}
	return func() { os.Remove(path) }, nil
}

// resolveBot builds the Discord client for the invoking user (mu-5,
// docs/multi-user.md §3/§4). Identity is the -owner <id> flag, else
// $JARVIS_USER, else the default owner. A record with a bot.secret routes the
// message through that user's own bot and DM target; anything else —
// no record, no secret, unreadable secret, no discord_user_id — falls
// back to the legacy env bot (DISCORD_BOT_TOKEN / DISCORD_OWNER_ID),
// which is Nathan's bot until his record carries a secret of its own.
func resolveBot(signalFile string) (*chat.Discord, error) {
	id := ownerFromArgs()
	if id == "" {
		id = os.Getenv("JARVIS_USER")
	}
	if id == "" {
		id = users.DefaultOwner
	}
	if us, err := users.Load(users.DefaultPath()); err == nil {
		if u, ok := users.Get(us, id); ok && u.Bot != nil && u.Bot.Secret != "" {
			if u.DiscordUserID == "" {
				log.Printf("jarvis-discord: user %s has no discord_user_id; using the legacy bot", u.ID)
			} else if tok, err := secretToken(u.Bot.Secret); err != nil {
				log.Printf("jarvis-discord: secret %s for user %s not found; using the legacy bot", u.Bot.Secret, u.ID)
			} else {
				return chat.NewDiscord(chat.Config{
					Token:      tok,
					OwnerID:    u.DiscordUserID,
					SignalFile: signalFile,
				})
			}
		}
	}
	return chat.NewDiscord(chat.Config{
		Token:      os.Getenv("DISCORD_BOT_TOKEN"),
		OwnerID:    os.Getenv("DISCORD_OWNER_ID"),
		SignalFile: signalFile,
	})
}

// ownerFromArgs picks up "-owner <id>" / "-owner=<id>" / "--owner <id>"
// from anywhere in the command line.
func ownerFromArgs() string {
	for i, a := range os.Args {
		switch {
		case a == "-owner" || a == "--owner":
			if i+1 < len(os.Args) {
				return os.Args[i+1]
			}
		case strings.HasPrefix(a, "-owner="):
			return strings.TrimPrefix(a, "-owner=")
		case strings.HasPrefix(a, "--owner="):
			return strings.TrimPrefix(a, "--owner=")
		}
	}
	return ""
}

// secretToken reads one key from the secrets store (~/.local/share/
// jarvis/secrets, the same store the dashboard serves). The value never
// reaches a log line or an argument list.
func secretToken(name string) (string, error) {
	home, _ := os.UserHomeDir()
	store, err := secrets.Open(filepath.Join(home, ".local", "share", "jarvis"))
	if err != nil {
		return "", err
	}
	return store.Get(name)
}
