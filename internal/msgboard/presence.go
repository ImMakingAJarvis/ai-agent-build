// Presence tracking for message board channels with a 30-second throttle.
package msgboard

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// presenceTTL is how long an identity is considered "online" after its last touch.
	presenceTTL = 30 * time.Second
	// presenceThrottle is the minimum interval between writes for the same identity.
	presenceThrottle = 30 * time.Second

	presencePfx    = "jarvis:board:presence:"
	presenceZSetPfx = "jarvis:board:presence-zset:"
)

func presenceKey(ch string) string {
	return presencePfx + ch
}

func presenceZSetKey(ch string) string {
	return presenceZSetPfx + ch
}

// Touch records that identity is active on channel ch. It only writes when
// the stored timestamp is older than 30 seconds (the throttle), so repeated
// calls within 30 seconds are cheap no-ops.
func (b *Board) Touch(ch, identity string) error {
	if ch == "" || identity == "" {
		return errors.New("msgboard: empty channel or identity")
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	now := time.Now()
	nowUnix := now.UnixNano()

	// Check the current timestamp for this identity.
	current, err := b.rdb.HGet(ctx, presenceKey(ch), identity).Result()
	if err == nil {
		// Parse the stored timestamp.
		stored, parseErr := strconv.ParseInt(current, 10, 64)
		if parseErr == nil {
			// If the stored timestamp is within the throttle window, skip the write.
			elapsed := time.Duration(nowUnix - stored)
			if elapsed < presenceThrottle {
				return nil
			}
		}
	} else if err != redis.Nil {
		return fmt.Errorf("msgboard: presence hget %s/%s: %w", ch, identity, err)
	}

	// Write the new timestamp to the hash and zset.
	pipe := b.rdb.Pipeline()
	pipe.HSet(ctx, presenceKey(ch), identity, strconv.FormatInt(nowUnix, 10))
	pipe.ZAdd(ctx, presenceZSetKey(ch), redis.Z{
		Score:  float64(nowUnix),
		Member: identity,
	})
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("msgboard: presence touch %s/%s: %w", ch, identity, err)
	}
	return nil
}

// Who returns the list of identities that are currently online on channel ch,
// after pruning expired entries. An identity is online if it has been touched
// within the last 30 seconds.
func (b *Board) Who(ch string) ([]string, error) {
	if ch == "" {
		return nil, errors.New("msgboard: empty channel")
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()

	// Prune expired entries first.
	if err := b.pruneExpired(ctx, ch); err != nil {
		return nil, err
	}

	// Return all remaining members.
	members, err := b.rdb.HKeys(ctx, presenceKey(ch)).Result()
	if err != nil {
		return nil, fmt.Errorf("msgboard: presence who %s: %w", ch, err)
	}
	return members, nil
}

// pruneExpired removes identities from the presence hash and zset whose
// timestamp is older than the presence TTL (30 seconds).
func (b *Board) pruneExpired(ctx context.Context, ch string) error {
	cutoff := time.Now().Add(-presenceTTL).UnixNano()

	// Get all members with scores less than the cutoff (expired).
	expired, err := b.rdb.ZRangeByScore(ctx, presenceZSetKey(ch), &redis.ZRangeBy{
		Min: "-inf",
		Max: strconv.FormatInt(cutoff, 10),
	}).Result()
	if err != nil {
		return fmt.Errorf("msgboard: presence prune %s: %w", ch, err)
	}

	if len(expired) == 0 {
		return nil
	}

	// Remove from both the zset and the hash.
	pipe := b.rdb.Pipeline()
	pipe.ZRem(ctx, presenceZSetKey(ch), expired)
	for _, identity := range expired {
		pipe.HDel(ctx, presenceKey(ch), identity)
	}
	_, err = pipe.Exec(ctx)
	if err != nil {
		return fmt.Errorf("msgboard: presence prune exec %s: %w", ch, err)
	}
	return nil
}