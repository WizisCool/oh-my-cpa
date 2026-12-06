package usage

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestExtractQuotaSignalCodexAndClaudeBeforeHeaderTruncation(t *testing.T) {
	t.Parallel()
	base := time.Date(2026, 10, 23, 14, 0, 0, 0, time.UTC)

	// Add 60 alphabetically earlier diagnostic headers so FilterResponseHeaders drops x-codex-*
	// after MaxResponseHeaders (48), proving DecodeEvent extracts quota signals beforehand.
	var headerPairs []string
	for i := 0; i < 60; i++ {
		headerPairs = append(headerPairs, fmt.Sprintf(`"a-diag-%03d":["ok"]`, i))
	}
	headerPairs = append(headerPairs,
		`"X-Codex-Primary-Used-Percent":["92"]`,
		`"X-Codex-Primary-Window-Minutes":["300"]`,
		`"X-Codex-Primary-Reset-After-Seconds":["3600"]`,
		`"X-Codex-Secondary-Used-Percent":["55"]`,
		`"X-Codex-Secondary-Window-Minutes":["10080"]`,
		fmt.Sprintf(`"X-Codex-Secondary-Reset-At":["%d"]`, base.Add(48*time.Hour).Unix()),
	)
	raw := fmt.Sprintf(`{"request_id":"req-codex","provider":"codex","timestamp":%q,"response_headers":{%s}}`,
		base.Format(time.RFC3339), strings.Join(headerPairs, ","))

	event, err := DecodeEvent(raw, "default", base)
	if err != nil {
		t.Fatalf("DecodeEvent: %v", err)
	}
	if strings.Contains(event.ResponseHeaders, "x-codex-") {
		t.Fatalf("expected truncated diagnostic headers not to retain x-codex-*, got %s", event.ResponseHeaders)
	}
	if event.QuotaSignal == nil || len(event.QuotaSignal.Windows) != 2 {
		t.Fatalf("QuotaSignal = %+v, want 2 windows", event.QuotaSignal)
	}
	if event.QuotaSignal.Windows[0].ID != "five_hour" || event.QuotaSignal.Windows[0].UsedPercent != 92 || event.QuotaSignal.Windows[0].ResetAtMS != base.Add(time.Hour).UnixMilli() || event.QuotaSignal.Windows[0].PeriodHours != 5 || event.QuotaSignal.Windows[0].ResetAccuracy != "derived" {
		t.Fatalf("window[0] = %+v", event.QuotaSignal.Windows[0])
	}
	if event.QuotaSignal.Windows[1].ID != "weekly" || event.QuotaSignal.Windows[1].UsedPercent != 55 || event.QuotaSignal.Windows[1].ResetAtMS != base.Add(48*time.Hour).UnixMilli() || event.QuotaSignal.Windows[1].PeriodHours != 168 || event.QuotaSignal.Windows[1].ResetAccuracy != "exact" {
		t.Fatalf("window[1] = %+v", event.QuotaSignal.Windows[1])
	}

	// Model-scoped Codex sub-limit (Spark / code_review) must be ignored.
	sparkRaw := fmt.Sprintf(`{"request_id":"req-spark","provider":"codex","timestamp":%q,"response_headers":{"x-codex-active-limit":"codex_bengalfox","x-codex-primary-used-percent":"100","x-codex-primary-window-minutes":"300","x-codex-primary-reset-after-seconds":"600"}}`, base.Format(time.RFC3339))
	sparkEvent, err := DecodeEvent(sparkRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if sparkEvent.QuotaSignal != nil {
		t.Fatalf("expected nil QuotaSignal for model-scoped x-codex-active-limit, got %+v", sparkEvent.QuotaSignal)
	}

	// Codex monthly primary window and overflow-guarded reset-after-seconds.
	monthlyRaw := fmt.Sprintf(`{"request_id":"req-codex-month","provider":"chatgpt","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"35","x-codex-primary-window-minutes":"43200","x-codex-primary-reset-at":"%d","x-codex-secondary-used-percent":"10","x-codex-secondary-window-minutes":"1440","x-codex-secondary-reset-after-seconds":"1e20"}}`,
		base.Format(time.RFC3339), base.Add(15*24*time.Hour).Unix())
	monthlyEvent, err := DecodeEvent(monthlyRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if monthlyEvent.QuotaSignal == nil || monthlyEvent.QuotaSignal.Provider != "codex" || len(monthlyEvent.QuotaSignal.Windows) != 1 {
		t.Fatalf("Codex monthly QuotaSignal = %+v, want 1 monthly window", monthlyEvent.QuotaSignal)
	}
	if w := monthlyEvent.QuotaSignal.Windows[0]; w.ID != "monthly" || w.PeriodHours != 720 || w.ResetAccuracy != "exact" || w.UsedPercent != 35 {
		t.Fatalf("Codex monthly window = %+v", w)
	}

	// Claude unified rate limit headers (0..1 fraction -> 0..100%) with anthropic provider alias.
	claudeRaw := fmt.Sprintf(`{"request_id":"req-claude","provider":"anthropic","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.91","anthropic-ratelimit-unified-5h-reset":"%d","anthropic-ratelimit-unified-7d-utilization":"0.45","anthropic-ratelimit-unified-7d-reset":"%d"}}`,
		base.Format(time.RFC3339), base.Add(2*time.Hour).Unix(), base.Add(72*time.Hour).Unix())
	claudeEvent, err := DecodeEvent(claudeRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if claudeEvent.QuotaSignal == nil || claudeEvent.QuotaSignal.Provider != "claude" || len(claudeEvent.QuotaSignal.Windows) != 2 {
		t.Fatalf("Claude QuotaSignal = %+v", claudeEvent.QuotaSignal)
	}
	if claudeEvent.QuotaSignal.Windows[0].ID != "five_hour" || claudeEvent.QuotaSignal.Windows[0].UsedPercent != 91 || claudeEvent.QuotaSignal.Windows[0].PeriodHours != 5 || claudeEvent.QuotaSignal.Windows[0].ResetAccuracy != "exact" {
		t.Fatalf("Claude 5h = %+v", claudeEvent.QuotaSignal.Windows[0])
	}
	if claudeEvent.QuotaSignal.Windows[1].ID != "weekly" || claudeEvent.QuotaSignal.Windows[1].UsedPercent != 45 || claudeEvent.QuotaSignal.Windows[1].PeriodHours != 168 || claudeEvent.QuotaSignal.Windows[1].ResetAccuracy != "exact" {
		t.Fatalf("Claude 7d = %+v", claudeEvent.QuotaSignal.Windows[1])
	}

	// Claude rejected status resolves to 100% used even when utilization is present.
	rejectedRaw := fmt.Sprintf(`{"request_id":"req-claude-rej","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-status":"rejected","anthropic-ratelimit-unified-5h-utilization":"0.95","anthropic-ratelimit-unified-5h-reset":"%d","anthropic-ratelimit-unified-7d-status":"allowed","anthropic-ratelimit-unified-7d-reset":"%d"}}`,
		base.Format(time.RFC3339), base.Add(time.Hour).Unix(), base.Add(72*time.Hour).Unix())
	rejectedEvent, err := DecodeEvent(rejectedRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if rejectedEvent.QuotaSignal == nil || len(rejectedEvent.QuotaSignal.Windows) != 1 || rejectedEvent.QuotaSignal.Windows[0].ID != "five_hour" || rejectedEvent.QuotaSignal.Windows[0].UsedPercent != 100 {
		t.Fatalf("Claude rejected QuotaSignal = %+v, want 5h=100%% only", rejectedEvent.QuotaSignal)
	}

	// Codex 31-day monthly duration (44640 minutes = 744 hours) preserves exact PeriodHours.
	monthly31Raw := fmt.Sprintf(`{"request_id":"req-codex-month-31","provider":"codex","timestamp":%q,"response_headers":{"x-codex-primary-used-percent":"12","x-codex-primary-window-minutes":"44640","x-codex-primary-reset-at":"%d"}}`,
		base.Format(time.RFC3339), base.Add(31*24*time.Hour).Unix())
	monthly31Event, err := DecodeEvent(monthly31Raw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if monthly31Event.QuotaSignal == nil || len(monthly31Event.QuotaSignal.Windows) != 1 || monthly31Event.QuotaSignal.Windows[0].ID != "monthly" || monthly31Event.QuotaSignal.Windows[0].PeriodHours != 744 {
		t.Fatalf("Codex 31d monthly QuotaSignal = %+v, want period 744h", monthly31Event.QuotaSignal)
	}

	// Claude over-limit utilization > 1.0 (e.g. "1.05") must scale and clamp to 100%, not 1.05%.
	overageRaw := fmt.Sprintf(`{"request_id":"req-claude-over","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"1.05","anthropic-ratelimit-unified-5h-reset":"%d"}}`,
		base.Format(time.RFC3339), base.Add(2*time.Hour).Unix())
	overEvent, err := DecodeEvent(overageRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if overEvent.QuotaSignal == nil || len(overEvent.QuotaSignal.Windows) != 1 || overEvent.QuotaSignal.Windows[0].UsedPercent != 100 {
		t.Fatalf("Claude overage QuotaSignal = %+v, want 100%%", overEvent.QuotaSignal)
	}
}
