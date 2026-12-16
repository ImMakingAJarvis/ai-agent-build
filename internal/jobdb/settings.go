package jobdb

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PutSetting stores one of the store's own settings (cloud_workers,
// per_epic_parallel, served, band_order, default_affinity, ...) as the
// same text the settings file holds. The store's settings seam mirrors
// every write here so the picker on any node can read the queue's
// preferences from the database (Design §5).
func PutSetting(ctx context.Context, q Querier, name, value string) error {
	if name == "" {
		return errors.New("jobdb: PutSetting: name is required")
	}
	_, err := q.Exec(ctx, `
		INSERT INTO store_settings (name, value)
		VALUES ($1, $2)
		ON CONFLICT (name) DO UPDATE
		SET value = EXCLUDED.value, updated_at = now()`,
		name, value)
	if err != nil {
		return fmt.Errorf("jobdb: put setting %s: %w", name, err)
	}
	return nil
}

// GetSetting returns one setting's value. A missing setting answers
// ("", nil): the caller applies its default, exactly as with the file seam
// (agentjob getSetting).
func GetSetting(ctx context.Context, q Querier, name string) (string, error) {
	var value string
	err := q.QueryRow(ctx,
		`SELECT value FROM store_settings WHERE name = $1`, name).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("jobdb: get setting %s: %w", name, err)
	}
	return value, nil
}
