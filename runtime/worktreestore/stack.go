package worktreestore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// StackResult says where each requested branch stands in an instance tree.
type StackResult struct {
	Head      string   // the tree's commit before the worker's own work
	Included  []string // in the tree
	Conflicts []string // did not merge cleanly; the tree is without them
	Skipped   []string // not merged: the tree already holds work
}

// stackRecord remembers the commit stacking left behind, so Finish can tell
// a tree with only other people's commits from one with work of its own. It
// lives in the mirror, not the tree: a released branch keeps its commits.
type stackRecord struct {
	Head string `json:"head"`
}

func (s *Store) stackPath(slug, instanceID string) string {
	return filepath.Join(s.MirrorPath(slug), "jarvis-stack", instanceID+".json")
}

// stackHead returns the recorded commit, or "" when the tree is not stacked.
func (s *Store) stackHead(slug, instanceID string) (string, error) {
	b, err := os.ReadFile(s.stackPath(slug, instanceID))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var rec stackRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return "", fmt.Errorf("worktreestore: stack record of %s: %w", instanceID, err)
	}
	return rec.Head, nil
}

// Stack merges the origin branches of unmerged pull requests into an
// instance tree, in order, so a worker can build on code main does not have
// yet. Only a tree without work of its own is changed; in any other tree a
// missing branch is reported as skipped. A branch that conflicts is left out
// and the merge undone. Call Get first: it refreshes the remote refs.
func (s *Store) Stack(ctx context.Context, slug, instanceID string, branches []string) (StackResult, error) {
	var res StackResult
	if err := checkName(slug, "slug"); err != nil {
		return res, err
	}
	if err := checkName(instanceID, "instance-id"); err != nil {
		return res, err
	}
	path := filepath.Join(s.TreesDir(slug), instanceID)
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return res, fmt.Errorf("worktreestore: instance tree %s is missing", path)
	}
	head := func() (string, error) {
		out, err := gitOut(ctx, path, "rev-parse", "HEAD")
		return strings.TrimSpace(out), err
	}
	cur, err := head()
	if err != nil {
		return res, err
	}
	recorded, err := s.stackHead(slug, instanceID)
	if err != nil {
		return res, err
	}
	ahead, err := gitOut(ctx, path, "rev-list", "--count", DefaultBase+"..HEAD")
	if err != nil {
		return res, err
	}
	changes, err := changedPaths(ctx, path)
	if err != nil {
		return res, err
	}
	fresh := len(changes) == 0 && (strings.TrimSpace(ahead) == "0" || cur == recorded)

	for _, b := range branches {
		if b == "" || strings.HasPrefix(b, "-") || strings.Contains(b, "..") {
			return res, fmt.Errorf("worktreestore: branch %q is not allowed", b)
		}
		ref := "refs/remotes/origin/" + b
		if _, err := gitRun(ctx, path, "rev-parse", "--verify", "--quiet", ref); err != nil {
			res.Skipped = append(res.Skipped, b) // deleted on origin
			continue
		}
		if _, err := gitRun(ctx, path, "merge-base", "--is-ancestor", ref, "HEAD"); err == nil {
			res.Included = append(res.Included, b)
			continue
		}
		if !fresh {
			res.Skipped = append(res.Skipped, b)
			continue
		}
		if _, err := gitRun(ctx, path, "merge", "--no-edit", "-m", "Stack on "+b, ref); err != nil {
			unmerged, uerr := gitOut(ctx, path, "ls-files", "--unmerged")
			if uerr != nil {
				return res, uerr
			}
			if strings.TrimSpace(unmerged) == "" {
				return res, fmt.Errorf("worktreestore: stack on %s: %w", b, err)
			}
			if _, err := gitRun(ctx, path, "merge", "--abort"); err != nil {
				return res, err
			}
			res.Conflicts = append(res.Conflicts, b)
			continue
		}
		res.Included = append(res.Included, b)
		// Recorded after every merge: a later failure must not make these
		// commits look like the worker's.
		if cur, err = head(); err != nil {
			return res, err
		}
		if err := s.writeStackRecord(slug, instanceID, cur); err != nil {
			return res, err
		}
		recorded = cur
	}
	res.Head = recorded
	if res.Head == "" && fresh {
		res.Head = cur
	}
	return res, nil
}

func (s *Store) writeStackRecord(slug, instanceID, head string) error {
	p := s.stackPath(slug, instanceID)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	b, err := json.Marshal(stackRecord{Head: head})
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
