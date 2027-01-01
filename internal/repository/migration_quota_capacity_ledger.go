package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// repairQuotaCapacityCycleLedgerTx ensures all four columns introduced by
// migration 084 exist on quota_capacity_cycles.
//
// Databases upgraded against an early development revision of 084 recorded
// version 84 with only owner_fingerprint and last_observed_at_ms, leaving
// owner_cutoff_ms and terminal_point_json absent. Databases that applied the
// final 084 already have all four columns. SQLite has no ADD COLUMN IF NOT
// EXISTS, so each column is checked before altering the table.
func repairQuotaCapacityCycleLedgerTx(ctx context.Context, tx *sql.Tx, _ *DB) error {
	if tx == nil {
		return errors.New("migration transaction is required")
	}
	columns := []struct {
		name string
		ddl  string
	}{
		{
			name: "owner_fingerprint",
			ddl:  `ALTER TABLE quota_capacity_cycles ADD COLUMN owner_fingerprint TEXT NOT NULL DEFAULT ''`,
		},
		{
			name: "owner_cutoff_ms",
			ddl:  `ALTER TABLE quota_capacity_cycles ADD COLUMN owner_cutoff_ms INTEGER NOT NULL DEFAULT 0`,
		},
		{
			name: "last_observed_at_ms",
			ddl:  `ALTER TABLE quota_capacity_cycles ADD COLUMN last_observed_at_ms INTEGER NOT NULL DEFAULT 0`,
		},
		{
			name: "terminal_point_json",
			ddl:  `ALTER TABLE quota_capacity_cycles ADD COLUMN terminal_point_json TEXT NOT NULL DEFAULT ''`,
		},
	}
	for _, col := range columns {
		exists, err := tableHasColumn(ctx, tx, "quota_capacity_cycles", col.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		if _, err := tx.ExecContext(ctx, col.ddl); err != nil {
			return fmt.Errorf("add quota_capacity_cycles.%s: %w", col.name, err)
		}
	}
	return nil
}
