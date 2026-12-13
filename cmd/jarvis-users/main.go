// jarvis-users is the CLI for the multi-user store (plan card mu-2,
// contract in docs/multi-user.md §1): list the users, show one, add a
// person or agent, and edit fields. The store is one JSON file
// (~/.local/share/jarvis/users.json, or $JARVIS_USERS_FILE); with no file
// the default owner "nathan" is what every command sees.
//
//	jarvis-users list                            all users, one per line
//	jarvis-users show <id>                      one user as JSON
//	jarvis-users add -id <id> -name <n> -kind human|agent -role owner|member
//	        [-discord <snowflake>] [-priority N]
//	jarvis-users set <id> key=value [key=value...]
//
// `set` keys: display_name, discord_user_id, priority, role, bot.name,
// bot.secret, disabled. role=owner is refused for a second person, and
// there is no rm in v1 — retire a user with `set <id> disabled=true`.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/users"
)

const usage = `usage:
  jarvis-users list                            all users, one per line
  jarvis-users show <id>                      one user as JSON
  jarvis-users add -id <id> -name <name> -kind human|agent -role owner|member
                [-discord <snowflake>] [-priority N]
  jarvis-users set <id> key=value [key=value...]

set keys: display_name, discord_user_id, priority, role, bot.name,
bot.secret, disabled. role=owner is refused for a second person;
retire a user with "set <id> disabled=true" (no rm in v1).`

func fail(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "jarvis-users: "+format+"\n", a...)
	os.Exit(1)
}

func printJSON(v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fail("%v", err)
	}
	fmt.Println(string(b))
}

func mustLoad() []users.User {
	us, err := users.Load(users.DefaultPath())
	if err != nil {
		fail("%v", err)
	}
	return us
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "list":
		cmdList()
	case "show":
		cmdShow()
	case "add":
		cmdAdd()
	case "set":
		cmdSet()
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "jarvis-users: unknown command %q\n\n", os.Args[1])
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
}

func cmdList() {
	us := mustLoad()
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tKIND\tROLE\tPRIO\tDISCORD\tBOT\tDISABLED")
	for _, u := range us {
		bot := "—"
		if u.Bot != nil {
			if u.Bot.Name != "" {
				bot = u.Bot.Name
			} else if u.Bot.Secret != "" {
				bot = u.Bot.Secret
			}
		}
		dis := ""
		if u.Disabled {
			dis = "yes"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\t%s\n",
			u.ID, u.DisplayName, u.Kind, u.Role, u.Priority, u.DiscordUserID, bot, dis)
	}
	w.Flush()
}

func cmdShow() {
	args := os.Args[2:]
	if len(args) != 1 {
		fail("show takes one user id")
	}
	u, ok := users.Get(mustLoad(), args[0])
	if !ok {
		fail("no user %q", args[0])
	}
	printJSON(u)
}

func cmdAdd() {
	fs := flag.NewFlagSet("add", flag.ExitOnError)
	id := fs.String("id", "", "user id (slug, immutable once set)")
	name := fs.String("name", "", "display name")
	kind := fs.String("kind", "", "human or agent")
	role := fs.String("role", "", "owner or member")
	discord := fs.String("discord", "", "Discord snowflake (optional)")
	prio := fs.Int("priority", 0, "priority (default: 100 owner, 50 member)")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}
	if *id == "" || *name == "" || *kind == "" || *role == "" {
		fail("add needs -id, -name, -kind and -role\n\n" + usage)
	}
	us := mustLoad()
	if *role == users.RoleOwner {
		for _, x := range us {
			if x.Role == users.RoleOwner {
				fail("there is already an owner (%q); exactly one owner is allowed", x.ID)
			}
		}
	}
	us, err := users.Add(us, users.User{
		ID:            *id,
		DisplayName:   *name,
		Kind:          *kind,
		Role:          *role,
		DiscordUserID: *discord,
		Priority:      *prio,
	})
	if err != nil {
		fail("%v", err)
	}
	if err := users.Save(users.DefaultPath(), us); err != nil {
		fail("%v", err)
	}
	u, _ := users.Get(us, *id)
	printJSON(u)
}

func cmdSet() {
	args := os.Args[2:]
	if len(args) < 2 {
		fail("set takes a user id and key=value pairs\n\n" + usage)
	}
	id := args[0]
	us := mustLoad()
	u, ok := users.Get(us, id)
	if !ok {
		fail("no user %q", id)
	}
	isOwner := u.Role == users.RoleOwner
	us, err := users.Update(us, id, func(u *users.User) {
		for _, kv := range args[1:] {
			k, v, found := strings.Cut(kv, "=")
			if !found {
				fail("set: %q is not key=value", kv)
			}
			switch k {
			case "display_name":
				u.DisplayName = v
			case "discord_user_id":
				u.DiscordUserID = v
			case "priority":
				n, err := strconv.Atoi(v)
				if err != nil {
					fail("set: priority %q is not a number", v)
				}
				u.Priority = n
			case "role":
				if v != users.RoleOwner && v != users.RoleMember {
					fail("set: role must be owner or member")
				}
				if v == users.RoleOwner && !isOwner {
					fail("set: role=owner is refused for %q — there is already an owner", id)
				}
				u.Role = v
			case "bot.name":
				if u.Bot == nil {
					u.Bot = &users.Bot{}
				}
				u.Bot.Name = v
			case "bot.secret":
				if u.Bot == nil {
					u.Bot = &users.Bot{}
				}
				u.Bot.Secret = v
			case "disabled":
				b, err := strconv.ParseBool(v)
				if err != nil {
					fail("set: disabled %q is not a boolean", v)
				}
				u.Disabled = b
			default:
				fail("set: unknown key %q (display_name, discord_user_id, priority, role, bot.name, bot.secret, disabled)", k)
			}
		}
	})
	if err != nil {
		fail("%v", err)
	}
	if err := users.Save(users.DefaultPath(), us); err != nil {
		fail("%v", err)
	}
	u, _ = users.Get(us, id)
	printJSON(u)
}