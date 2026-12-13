package reviewplane

import (
	"testing"
)

// TestRoute is the four-row table from Job 11b of
// docs/pr-review-build-plan.md, plus the row-2 condition made explicit: a
// body that names the author itself is still a guess. No Plane calls.
func TestRoute(t *testing.T) {
	// The map from Plane user id to model id. user-nathan is on purpose
	// not in it: Nathan is not a model. The local model's id follows the
	// fact (config/facts.yaml executor.local), not a literal.
	local := localModelID(t)
	userModels := map[string]string{
		"user-sonnet": "sonnet",
		"user-opus":   "opus",
		"user-fable":  "fable",
		"user-local":  local,
	}
	rows := []struct {
		name        string
		comment     Comment
		authorModel string
		namedModel  string
		wantTarget  string
		wantGuess   bool
	}{
		{
			name:        "reply to Opus's user id",
			comment:     Comment{AuthorID: "user-local", ParentAuthorID: "user-opus", Body: "fixed the gate"},
			authorModel: local,
			wantTarget:  "opus",
		},
		{
			name:        "body names sonnet, not the author model",
			comment:     Comment{AuthorID: "user-nathan", Body: "sonnet please look"},
			authorModel: local,
			namedModel:  "sonnet",
			wantTarget:  "sonnet",
		},
		{
			name:        "no reply parent, body names nothing",
			comment:     Comment{AuthorID: "user-nathan", Body: "looks fine"},
			authorModel: local,
			wantTarget:  local,
			wantGuess:   true,
		},
		{
			name:        "reply to Nathan's user id, body empty",
			comment:     Comment{AuthorID: "user-local", ParentAuthorID: "user-nathan", Body: ""},
			authorModel: local,
			wantTarget:  local,
			wantGuess:   true,
		},
		{
			name:        "body names the author model itself",
			comment:     Comment{AuthorID: "user-nathan", Body: local + " what do you think"},
			authorModel: local,
			namedModel:  local,
			wantTarget:  local,
			wantGuess:   true,
		},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			got, guessed := Route(row.comment, userModels, row.authorModel, row.namedModel)
			if got != row.wantTarget || guessed != row.wantGuess {
				t.Errorf("Route = (%q, %v), want (%q, %v)", got, guessed, row.wantTarget, row.wantGuess)
			}
		})
	}
}
