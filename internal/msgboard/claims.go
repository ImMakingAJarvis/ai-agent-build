// Atomic file claim operations for msgboard, ensuring all-or-nothing
// claim writes with conflict detection in both prefix directions.
package msgboard

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"time"
)

//go:embed claims.lua
var claimsScript string

//go:embed claims_check.lua
var claimsCheckScript string

const (
	// claimTTL is how long a claim is held before it expires.
	claimTTL = 5 * time.Minute

	claimsPfx       = "jarvis:board:claims:"
	claimsExpiryPfx = "jarvis:board:claims-expiry:"
)

// Conflict describes a claim conflict: which path is contested and by whom.
type Conflict struct {
	Path    string // the contested path
	ByJob   string // the job that currently holds the claim
}

func claimsKey(ch string) string {
	return claimsPfx + ch
}

func claimsExpiryKey(ch string) string {
	return claimsExpiryPfx + ch
}

// Check returns any conflicts for the given paths without claiming them.
// It checks for exact path conflicts and prefix conflicts in both directions
// (directories end with "/"). Self-conflicts (same job) are never reported.
func (b *Board) Check(ch, job string, paths []string) ([]Conflict, error) {
	if ch == "" || job == "" {
		return nil, errors.New("msgboard: empty channel or job")
	}
	if len(paths) == 0 {
		return nil, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	now := time.Now().UnixNano()
	ttl := int64(claimTTL)

	// Build args array: job, now, ttl, then all paths.
	args := make([]interface{}, 0, 3+len(paths))
	args = append(args, job, strconv.FormatInt(now, 10), strconv.FormatInt(ttl, 10))
	for _, p := range paths {
		args = append(args, p)
	}

	// Call the check-only Lua script.
	result, err := b.rdb.Eval(ctx, claimsCheckScript, []string{
		claimsKey(ch),
		claimsExpiryKey(ch),
	}, args...).Result()
	if err != nil {
		return nil, fmt.Errorf("msgboard: claims check %s: %w", ch, err)
	}

	// Parse the result: it's a flat array of path, job pairs.
	return parseConflicts(result), nil
}

// Claim atomically claims the given paths for the job. If any path conflicts
// with an existing claim by a different job, the entire operation is rolled
// back and an error is returned. Self-conflicts are allowed.
func (b *Board) Claim(ch, job string, paths []string) error {
	if ch == "" || job == "" {
		return errors.New("msgboard: empty channel or job")
	}
	if len(paths) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	now := time.Now().UnixNano()
	ttl := int64(claimTTL)

	// Build args array: job, now, ttl, then all paths.
	args := make([]interface{}, 0, 3+len(paths))
	args = append(args, job, strconv.FormatInt(now, 10), strconv.FormatInt(ttl, 10))
	for _, p := range paths {
		args = append(args, p)
	}

	// Call the claim Lua script (atomic check-and-write).
	result, err := b.rdb.Eval(ctx, claimsScript, []string{
		claimsKey(ch),
		claimsExpiryKey(ch),
	}, args...).Result()
	if err != nil {
		return fmt.Errorf("msgboard: claims claim %s: %w", ch, err)
	}

	// If the script returned conflicts, the claim failed.
	conflicts := parseConflicts(result)
	if len(conflicts) > 0 {
		return fmt.Errorf("msgboard: claim conflicts on %s: %v", ch, conflicts)
	}

	return nil
}

// Release removes all claims held by the job on channel ch.
func (b *Board) Release(ch, job string) error {
	if ch == "" || job == "" {
		return errors.New("msgboard: empty channel or job")
	}

	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	// Get all claims and find which ones belong to this job.
	claims, err := b.rdb.HGetAll(ctx, claimsKey(ch)).Result()
	if err != nil {
		return fmt.Errorf("msgboard: claims release %s: %w", ch, err)
	}

	var toRelease []string
	for path, claimedBy := range claims {
		if claimedBy == job {
			toRelease = append(toRelease, path)
		}
	}

	if len(toRelease) == 0 {
		return nil
	}

	// Remove from both the claims hash and the expiry hash.
	pipe := b.rdb.Pipeline()
	for _, path := range toRelease {
		pipe.HDel(ctx, claimsKey(ch), path)
		pipe.HDel(ctx, claimsExpiryKey(ch), path)
	}
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("msgboard: claims release exec %s: %w", ch, err)
	}

	return nil
}

// CheckStaged is like Check but intended for pre-commit hooks: it checks
// the staged files for conflicts without claiming them.
func (b *Board) CheckStaged(ch, job string, files []string) ([]Conflict, error) {
	// For now, CheckStaged is identical to Check. In the future, it could
	// filter out files that are already staged or apply different rules.
	return b.Check(ch, job, files)
}

// parseConflicts converts the Lua script result (a flat array of path, job
// pairs) into a slice of Conflict structs.
func parseConflicts(result interface{}) []Conflict {
	raw, ok := result.([]interface{})
	if !ok || len(raw) == 0 {
		return nil
	}

	var conflicts []Conflict
	for i := 0; i < len(raw); i += 2 {
		if i+1 >= len(raw) {
			// Malformed result, skip.
			break
		}
		path, _ := raw[i].(string)
		byJob, _ := raw[i+1].(string)
		if path != "" && byJob != "" {
			conflicts = append(conflicts, Conflict{
				Path:  path,
				ByJob: byJob,
			})
		}
	}
	return conflicts
}