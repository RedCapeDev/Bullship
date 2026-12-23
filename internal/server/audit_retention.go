package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"
)

func (a *App) purgeAudit(ctx context.Context) error {
	raw, err := a.authz.Setting("audit_retention_days")
	if err != nil {
		return fmt.Errorf("read audit retention setting: %w", err)
	}
	var days int
	if err := json.Unmarshal(raw, &days); err != nil || days < 0 || days > 36500 {
		return fmt.Errorf("invalid audit retention setting %s", raw)
	}
	if days == 0 {
		return nil
	}
	cutoff := a.now().UTC().Add(-time.Duration(days) * 24 * time.Hour).UnixMilli()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	events, err := tx.ExecContext(ctx, `DELETE FROM events WHERE at < ?`, cutoff)
	if err != nil {
		return err
	}
	logins, err := tx.ExecContext(ctx, `DELETE FROM login_events WHERE at < ?`, cutoff)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	eventCount, err := events.RowsAffected()
	if err != nil {
		return err
	}
	loginCount, err := logins.RowsAffected()
	if err != nil {
		return err
	}
	if eventCount+loginCount > 0 {
		slog.Info("audit retention purge", "events", eventCount, "login_events", loginCount, "retention_days", days)
	}
	return nil
}
