package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"

	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

type structuredUsageValue struct {
	details *usage.StructuredUsageDetails
	plugin  *usage.PluginUsage
}

// Plugin evidence shares the immutable storage envelope, not the existing
// structured usage response or its accounting and diagnostics contract.
type storedStructuredUsage struct {
	*usage.StructuredUsageDetails
	Measurements []usage.PluginMeasurement `json:"measurements,omitempty"`
}

func (value structuredUsageValue) Value() (driver.Value, error) {
	if value.plugin != nil && value.plugin.Measurement.Value != nil {
		encoded, err := json.Marshal(storedStructuredUsage{
			StructuredUsageDetails: usage.SanitizeStructuredUsage(value.details),
			Measurements:           []usage.PluginMeasurement{value.plugin.Measurement},
		})
		if err != nil {
			return nil, fmt.Errorf("encode request measurement: %w", err)
		}
		return string(encoded), nil
	}
	encoded, err := usage.EncodeStructuredUsage(value.details)
	if err != nil {
		return nil, fmt.Errorf("encode structured usage: %w", err)
	}
	if encoded == "" {
		return nil, nil
	}
	return encoded, nil
}

func decodeStoredStructuredUsage(stored sql.NullString, executorType string) (*usage.StructuredUsageDetails, *usage.PluginUsage, error) {
	var payload storedStructuredUsage
	if stored.Valid {
		if err := json.Unmarshal([]byte(stored.String), &payload); err != nil {
			return nil, nil, fmt.Errorf("read stored structured usage: %w", err)
		}
	}
	return usage.SanitizeStructuredUsage(payload.StructuredUsageDetails), usage.ResolvePluginUsage(executorType, payload.Measurements), nil
}

// Only the records page needs this extra projection; routing and analytics do not
// read measurement evidence. Read it for the visible page, not the full window.
func (r *Repository) attachPluginUsage(ctx context.Context, items []UsageEventRow) error {
	var ids []any
	byID := map[int64]*UsageEventRow{}
	for i := range items {
		item := &items[i]
		item.PluginUsage = usage.ResolvePluginUsage(item.ExecutorType, nil)
		if item.PluginUsage != nil {
			ids = append(ids, item.ID)
			byID[item.ID] = item
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := r.SQL().QueryContext(ctx, `
		SELECT id, json_extract(structured_usage, '$.measurements')
		FROM usage_events WHERE id IN (`+placeholders(len(ids))+`)`, ids...)
	if err != nil {
		return fmt.Errorf("list request measurements: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var stored sql.NullString
		if err := rows.Scan(&id, &stored); err != nil {
			return fmt.Errorf("scan request measurements: %w", err)
		}
		if !stored.Valid {
			continue
		}
		var measurements []usage.PluginMeasurement
		if err := json.Unmarshal([]byte(stored.String), &measurements); err != nil {
			return fmt.Errorf("read request measurements: %w", err)
		}
		item := byID[id]
		item.PluginUsage = usage.ResolvePluginUsage(item.ExecutorType, measurements)
	}
	return rows.Err()
}
