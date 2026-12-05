package usage

import (
	"encoding/json"
	"math"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pluginregistry"
)

// PluginMeasurement is upstream metering, independent of token accounting and pricing.
type PluginMeasurement struct {
	Name  string   `json:"name"`
	Unit  string   `json:"unit"`
	Value *float64 `json:"value,omitempty"`
}

// PluginUsage identifies a supported execution even if its primary measurement was not reported.
type PluginUsage struct {
	PluginID    string
	Measurement PluginMeasurement
}

type pluginMeter struct {
	name string
	unit string
}

// Compatibility here covers the CPA execution ID and the plugin's metering contract,
// not the publisher or installation source. Each entry names the primary per-request meter.
var pluginMeters = map[string]pluginMeter{
	pluginregistry.WorkBuddyOAuthID: {name: "credits", unit: "credits"},
}

const maxPluginMeasurements = 32 // CPA's per-execution measurement limit.

// ResolvePluginUsage matches CPA's execution label, not a provider name or live catalog entry.
func ResolvePluginUsage(executorType string, measurements []PluginMeasurement) *PluginUsage {
	return resolvePluginUsage(pluginMeters, executorType, measurements)
}

func resolvePluginUsage(meters map[string]pluginMeter, executorType string, measurements []PluginMeasurement) *PluginUsage {
	id, ok := strings.CutPrefix(executorType, "plugin:")
	if !ok {
		return nil
	}
	meter, ok := meters[id]
	if !ok {
		return nil
	}
	result := &PluginUsage{PluginID: id, Measurement: PluginMeasurement{Name: id + ":" + meter.name, Unit: meter.unit}}
	for _, m := range measurements {
		if m.Name == result.Measurement.Name && m.Unit == result.Measurement.Unit && validPluginMeasurementValue(m.Value) {
			result.Measurement.Value = m.Value
		}
	}
	return result
}

func decodePluginMeasurements(raw json.RawMessage, executorType string, partial *bool) []PluginMeasurement {
	result := ResolvePluginUsage(executorType, nil)
	if result == nil {
		return nil
	}
	items := decodeUsageField[[]json.RawMessage](raw, partial)
	if items == nil {
		return nil
	}
	if len(*items) > maxPluginMeasurements {
		*partial = true
	}
	for _, item := range (*items)[:min(len(*items), maxPluginMeasurements)] {
		m := decodeUsageField[PluginMeasurement](item, partial)
		if m == nil || m.Name != result.Measurement.Name {
			continue
		}
		if m.Unit != result.Measurement.Unit || !validPluginMeasurementValue(m.Value) {
			*partial = true
			continue
		}
		// CPA resolves duplicate names with last-write-wins, not a sum.
		result.Measurement.Value = m.Value
	}
	if result.Measurement.Value == nil {
		return nil
	}
	return []PluginMeasurement{result.Measurement}
}

func validPluginMeasurementValue(value *float64) bool {
	return value != nil && *value >= 0 && !math.IsInf(*value, 0)
}
