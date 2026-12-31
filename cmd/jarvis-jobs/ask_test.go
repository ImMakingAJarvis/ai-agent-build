package main

import (
	"errors"
	"testing"

	"github.com/ImMakingAJarvis/ai-agent-build/internal/agentjob"
)

func TestAskWaitsForOpenPRs(t *testing.T) {
	const base = "https://github.com/o/r/pull/"
	old := lookupPR
	defer func() { lookupPR = old }()
	lookupPR = func(p agentjob.PRRef) (string, string, error) {
		switch p.Number {
		case 1:
			return "OPEN", base + "1", nil
		case 2:
			return "MERGED", base + "2", nil
		}
		return "", "", errors.New("no github")
	}
	for name, c := range map[string]struct {
		args  []string
		waits string
		fails bool
	}{
		"named":            {args: []string{"Ready?", "--pr", "1"}, waits: "PR #1"},
		"inferred":         {args: []string{"Please merge PR #1?"}, waits: "PR #1"},
		"merged is moot":   {args: []string{"Ready?", "--pr", "1", "--pr", "2"}, waits: "PR #1"},
		"inferred merged":  {args: []string{"PR #2 was merged, revert it?"}},
		"all named merged": {args: []string{"Ready?", "--pr", "2"}, fails: true},
		"github down":      {args: []string{"Ready?", "--pr", "3"}, waits: "PR #3"},
	} {
		t.Run(name, func(t *testing.T) {
			st, err := agentjob.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.Ingest(agentjob.Spec{ID: "j", Title: "t"}); err != nil {
				t.Fatal(err)
			}
			if err := st.SetStatus("j", agentjob.State{Status: agentjob.Running}); err != nil {
				t.Fatal(err)
			}
			err = cmdAsk(st, append([]string{"j"}, c.args...))
			if (err != nil) != c.fails {
				t.Fatalf("err %v, want failure %v", err, c.fails)
			}
			qs, _ := st.Questions()
			if c.fails {
				if j, _ := st.Get("j"); len(qs) != 0 || j.Status != agentjob.Running {
					t.Fatalf("a refused ask parked the job: %v %s", qs, j.Status)
				}
				return
			}
			if len(qs) != 1 || qs[0].PRList() != c.waits {
				t.Fatalf("questions %+v, want a wait for %q", qs, c.waits)
			}
			if c.waits == "PR #1" && qs[0].PRs[0].Repo != "o/r" {
				t.Fatalf("repo not recorded: %+v", qs[0].PRs)
			}
		})
	}
}
