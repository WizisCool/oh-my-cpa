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
	if event.QuotaSignal.Windows[0].ID != "five_hour" || event.QuotaSignal.Windows[0].UsedPercent != 92 || event.QuotaSignal.Windows[0].ResetAtMS != base.Add(time.Hour).UnixMilli() {
		t.Fatalf("window[0] = %+v", event.QuotaSignal.Windows[0])
	}
	if event.QuotaSignal.Windows[1].ID != "weekly" || event.QuotaSignal.Windows[1].UsedPercent != 55 || event.QuotaSignal.Windows[1].ResetAtMS != base.Add(48*time.Hour).UnixMilli() {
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

	// Claude unified rate limit headers (0..1 fraction -> 0..100%).
	claudeRaw := fmt.Sprintf(`{"request_id":"req-claude","provider":"claude","timestamp":%q,"response_headers":{"anthropic-ratelimit-unified-5h-utilization":"0.91","anthropic-ratelimit-unified-5h-reset":"%d","anthropic-ratelimit-unified-7d-utilization":"0.45","anthropic-ratelimit-unified-7d-reset":"%d"}}`,
		base.Format(time.RFC3339), base.Add(2*time.Hour).Unix(), base.Add(72*time.Hour).Unix())
	claudeEvent, err := DecodeEvent(claudeRaw, "default", base)
	if err != nil {
		t.Fatal(err)
	}
	if claudeEvent.QuotaSignal == nil || len(claudeEvent.QuotaSignal.Windows) != 2 {
		t.Fatalf("Claude QuotaSignal = %+v", claudeEvent.QuotaSignal)
	}
	if claudeEvent.QuotaSignal.Windows[0].ID != "five_hour" || claudeEvent.QuotaSignal.Windows[0].UsedPercent != 91 {
		t.Fatalf("Claude 5h = %+v", claudeEvent.QuotaSignal.Windows[0])
	}
	if claudeEvent.QuotaSignal.Windows[1].ID != "weekly" || claudeEvent.QuotaSignal.Windows[1].UsedPercent != 45 {
		t.Fatalf("Claude 7d = %+v", claudeEvent.QuotaSignal.Windows[1])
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
