package repository

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/usage"
)

// rawCommandCodePayload is one CPA usage record as the queue published it, kept
// in the shape the gateway actually emits: an endpoint that is a request line, a
// client address, a forwarded chain, both service tiers, and a served model that
// differs from the requested one. Every value is
// deliberately synthetic - documentation-range addresses (RFC 5737) and made-up
// identifiers - so the test never carries a real capture's addresses or indexes.
const rawCommandCodePayload = `{"accounting_version":2,"alias":"fixture-alias",` +
	`"api_key":"sk-fixture-caller-key","auth_index":"fixture-auth-index","auth_type":"apikey",` +
	`"access_provider":"config-inline","is_native_key":true,` +
	`"client_ip":"192.0.2.10","endpoint":"POST /v1/chat/completions",` +
	`"upstream_endpoint":"POST /v1/messages","upstream_origin":"https://relay.example.com:8443","upstream_transport":"websocket_relay",` +
	`"executor_type":"OpenAICompatExecutor","failed":false,"generate":true,"latency_ms":3614,` +
	`"model":"fixture-vendor/fixture-model","provider":"openai-compatible-fixture vendor",` +
	`"reasoning_effort":"high","request_id":"fixture-request-1","service_tier":"auto",` +
	`"response_service_tier":"default","response_model":"fixture-model-mini","x_forwarded_for":"198.51.100.7, 203.0.113.9",` +
	`"web_search_requests":0,"tool_usage_details":{"web_search_calls":0},` +
	`"requested_image_details":{"size":"1024x1024"},"image_details":{"size":"1536x1024"},` +
	`"iterations":[{"input_tokens":5,"cache_creation":{"by_ttl":{"5m":0}}}],` +
	`"cost_details":{"cost":0,"is_byok":false},"tokens":{"total_tokens":5,"text_input_tokens":0}}`

// TestRequestMetadataSurvivesIngestAndPersistence walks a raw payload through
// the real production path - decode, then insert - and reads it back through
// both the list and the single-record projections.
//
// The client address is a protected diagnostic value. It must survive decode and
// persistence exactly, while the list projection still omits it; a unit test on
// either half alone cannot prove that round trip.
func TestRequestMetadataSurvivesIngestAndPersistence(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	event, err := usage.DecodeEvent(rawCommandCodePayload, "default", time.Now())
	if err != nil {
		t.Fatalf("decode usage payload: %v", err)
	}
	if event.Endpoint != "POST /v1/chat/completions" {
		t.Fatalf("decoded endpoint = %q", event.Endpoint)
	}
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("insert usage event: %v", err)
	}

	page, err := repo.ListUsageEvents(context.Background(), UsageEventFilter{Limit: 5})
	if err != nil {
		t.Fatalf("list usage events: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("stored %d rows, want 1", len(page.Items))
	}
	row := page.Items[0]

	// The client address and the complete proxy chain must survive as received.
	if row.ClientIP == nil || *row.ClientIP != "192.0.2.10" {
		t.Fatalf("stored client IP = %v, want the original address", derefString(row.ClientIP))
	}
	if row.XForwardedFor == nil || *row.XForwardedFor != "198.51.100.7, 203.0.113.9" {
		t.Fatalf("stored forwarded-for = %v, want the complete chain", derefString(row.XForwardedFor))
	}
	if row.Endpoint != "POST /v1/chat/completions" {
		t.Fatalf("stored endpoint = %q", row.Endpoint)
	}
	if row.AuthIndex != "fixture-auth-index" || row.AuthType != "apikey" {
		t.Fatalf("stored routing source = %q/%q, want fixture-auth-index/apikey", row.AuthIndex, row.AuthType)
	}
	// Both tiers are distinct facts and neither may stand in for the other.
	if row.ServiceTier != "auto" {
		t.Fatalf("stored requested tier = %q, want auto", row.ServiceTier)
	}
	if row.ResponseServiceTier != "default" {
		t.Fatalf("stored response tier = %q, want default", row.ResponseServiceTier)
	}
	// The served model and the verdict about it travel together on both
	// projections: the list flags the row, the detail explains it.
	if row.ResponseModel != "fixture-model-mini" || !row.ModelSubstituted {
		t.Fatalf("stored served model = %q substituted = %v", row.ResponseModel, row.ModelSubstituted)
	}

	detail, err := repo.GetUsageEvent(context.Background(), row.ID)
	if err != nil {
		t.Fatalf("get usage event: %v", err)
	}
	if event.StructuredUsage == nil || !reflect.DeepEqual(detail.StructuredUsage, event.StructuredUsage) || row.StructuredUsage != nil {
		t.Fatalf("detail-only structured usage: list=%+v detail=%+v want=%+v", row.StructuredUsage, detail.StructuredUsage, event.StructuredUsage)
	}
	if detail.Endpoint != "POST /v1/chat/completions" {
		t.Fatalf("detail endpoint = %q", detail.Endpoint)
	}
	if detail.AuthIndex != "fixture-auth-index" || detail.AuthType != "apikey" {
		t.Fatalf("detail routing source = %q/%q, want fixture-auth-index/apikey", detail.AuthIndex, detail.AuthType)
	}
	if detail.ClientIP == nil || *detail.ClientIP != "192.0.2.10" {
		t.Fatalf("detail client IP = %v", derefString(detail.ClientIP))
	}
	if detail.XForwardedFor == nil || *detail.XForwardedFor != "198.51.100.7, 203.0.113.9" {
		t.Fatalf("detail forwarded-for = %v", derefString(detail.XForwardedFor))
	}
	if detail.ResponseServiceTier != "default" || detail.ServiceTier != "auto" {
		t.Fatalf("detail tiers = %q/%q", detail.ServiceTier, detail.ResponseServiceTier)
	}
	if detail.ResponseModel != "fixture-model-mini" || !detail.ModelSubstituted {
		t.Fatalf("detail served model = %q substituted = %v", detail.ResponseModel, detail.ModelSubstituted)
	}
	// The access path is diagnostic: the single-record view carries it while
	// the list projection omits it, like the other diagnostic fields.
	if row.AccessProvider != "" || row.IsNativeKey {
		t.Fatalf("list access = (%q, %v), want it omitted", row.AccessProvider, row.IsNativeKey)
	}
	if detail.AccessProvider != "config-inline" || !detail.IsNativeKey {
		t.Fatalf("detail access = (%q, %v), want (config-inline, true)", detail.AccessProvider, detail.IsNativeKey)
	}
	// Observed upstream target is single-record evidence only, never loaded on list pages.
	if row.UpstreamEndpoint != "" || row.UpstreamOrigin != "" || row.UpstreamTransport != "" {
		t.Fatalf("list upstream target = (%q, %q, %q), want omitted", row.UpstreamEndpoint, row.UpstreamOrigin, row.UpstreamTransport)
	}
	if detail.UpstreamEndpoint != "POST /v1/messages" || detail.UpstreamOrigin != "https://relay.example.com:8443" || detail.UpstreamTransport != usage.UpstreamTransportWebsocketRelay {
		t.Fatalf("detail upstream target = (%q, %q, %q), want (POST /v1/messages, https://relay.example.com:8443, websocket_relay)",
			detail.UpstreamEndpoint, detail.UpstreamOrigin, detail.UpstreamTransport)
	}
}

// TestCommitUsageDecodedKeepsRequestMetadata covers the inbox-backed ingest path,
// which shares the insert projection but has its own transaction and sanitizing
// boundary.
func TestCommitUsageDecodedKeepsRequestMetadata(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	written, err := repo.AppendUsageInbox(context.Background(), "default", "http_pull",
		[]string{rawCommandCodePayload}, time.Now())
	if err != nil {
		t.Fatalf("append usage inbox: %v", err)
	}
	if written != 1 {
		t.Fatalf("appended %d inbox rows, want 1", written)
	}
	pending, err := repo.ClaimUsageInboxBatch(context.Background(), 10)
	if err != nil {
		t.Fatalf("claim usage inbox batch: %v", err)
	}
	if len(pending) != 1 {
		t.Fatalf("claimed %d inbox rows, want 1", len(pending))
	}
	// Decode from what the inbox actually stored, not from the literal. Storage
	// projects the payload through RedactPayload, so decoding the original string
	// would skip the transformation the real collector always performs.
	event, err := usage.DecodeEventWithFingerprinter(pending[0].RawMessage, "default",
		time.UnixMilli(pending[0].PoppedAtMS), nil)
	if err != nil {
		t.Fatalf("decode stored payload: %v", err)
	}
	committed, err := repo.CommitUsageDecoded(context.Background(), []UsageDecoded{{InboxID: pending[0].ID, Event: event}})
	if err != nil {
		t.Fatalf("commit decoded usage: %v", err)
	}
	if committed != 1 {
		t.Fatalf("committed %d events, want 1", committed)
	}

	page, err := repo.ListUsageEvents(context.Background(), UsageEventFilter{Limit: 5})
	if err != nil {
		t.Fatalf("list usage events: %v", err)
	}
	if len(page.Items) != 1 {
		t.Fatalf("stored %d rows, want 1", len(page.Items))
	}
	row := page.Items[0]
	detail, detailErr := repo.GetUsageEvent(context.Background(), row.ID)
	if detailErr != nil || event.StructuredUsage == nil || !reflect.DeepEqual(detail.StructuredUsage, event.StructuredUsage) || row.StructuredUsage != nil {
		t.Fatalf("inbox structured usage: %+v want %+v: %v", detail.StructuredUsage, event.StructuredUsage, detailErr)
	}
	if row.ClientIP == nil || *row.ClientIP != "192.0.2.10" {
		t.Fatalf("stored client IP = %v, want the original address", derefString(row.ClientIP))
	}
	if row.XForwardedFor == nil || *row.XForwardedFor != "198.51.100.7, 203.0.113.9" {
		t.Fatalf("stored forwarded-for = %v, want the complete chain", derefString(row.XForwardedFor))
	}
	if row.Endpoint != "POST /v1/chat/completions" {
		t.Fatalf("stored endpoint = %q", row.Endpoint)
	}
	if row.ResponseModel != "fixture-model-mini" || !row.ModelSubstituted {
		t.Fatalf("stored served model = %q substituted = %v", row.ResponseModel, row.ModelSubstituted)
	}
	if row.UpstreamEndpoint != "" || row.UpstreamOrigin != "" || row.UpstreamTransport != "" {
		t.Fatalf("inbox list upstream target = (%q, %q, %q), want omitted", row.UpstreamEndpoint, row.UpstreamOrigin, row.UpstreamTransport)
	}
	if detail.UpstreamEndpoint != "POST /v1/messages" || detail.UpstreamOrigin != "https://relay.example.com:8443" || detail.UpstreamTransport != usage.UpstreamTransportWebsocketRelay {
		t.Fatalf("inbox detail upstream target = (%q, %q, %q)", detail.UpstreamEndpoint, detail.UpstreamOrigin, detail.UpstreamTransport)
	}
}

// TestMissingRequestMetadataStaysNull keeps absence honest: a payload without
// the optional fields must store nothing rather than a placeholder, which is
// what lets the console say "not captured" instead of showing a fake address.
func TestMissingRequestMetadataStaysNull(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	raw := `{"request_id":"no-metadata","provider":"openai","model":"m","tokens":{"total_tokens":1}}`
	event, err := usage.DecodeEvent(raw, "default", time.Now())
	if err != nil {
		t.Fatalf("decode usage payload: %v", err)
	}
	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{event}); err != nil {
		t.Fatalf("insert usage event: %v", err)
	}
	page, err := repo.ListUsageEvents(context.Background(), UsageEventFilter{Limit: 5})
	if err != nil {
		t.Fatalf("list usage events: %v", err)
	}
	row := page.Items[0]
	if row.ClientIP != nil || row.XForwardedFor != nil || row.Endpoint != "" {
		t.Fatalf("absent metadata was invented: ip=%v xff=%v endpoint=%q",
			derefString(row.ClientIP), derefString(row.XForwardedFor), row.Endpoint)
	}
	// The row still has to be readable, which is the history-compatibility
	// guarantee the console relies on.
	detail, err := repo.GetUsageEvent(context.Background(), row.ID)
	if err != nil || detail.StructuredUsage != nil || detail.UpstreamEndpoint != "" || detail.UpstreamOrigin != "" || detail.UpstreamTransport != "" {
		t.Fatalf("legacy detail invented evidence: structured=%+v upstream=(%q,%q,%q) err=%v",
			detail.StructuredUsage, detail.UpstreamEndpoint, detail.UpstreamOrigin, detail.UpstreamTransport, err)
	}
}

func TestUpstreamTargetPersistenceBoundary(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()

	id, err := repo.InsertUsageEvents(ctx, []usage.Event{{
		InstanceID:        "default",
		EventKey:          "upstream-dirty",
		RequestID:         "upstream-dirty",
		Provider:          "anthropic",
		Model:             "claude-sonnet-4-5",
		UpstreamEndpoint:  "POST /v1/messages?beta=true&key=fixture",
		UpstreamOrigin:    "https://user:pass@api.anthropic.com",
		UpstreamTransport: usage.UpstreamTransport("grpc"),
		TimestampMS:       time.Now().UnixMilli(),
	}})
	if err != nil {
		t.Fatalf("insert dirty upstream target: %v", err)
	}
	detail, err := repo.GetUsageEvent(ctx, id)
	if err != nil {
		t.Fatalf("get usage event: %v", err)
	}
	if detail.UpstreamEndpoint != "POST /v1/messages" || detail.UpstreamOrigin != "" || detail.UpstreamTransport != "" {
		t.Fatalf("persisted dirty upstream target = (%q, %q, %q), want (POST /v1/messages, \"\", \"\")",
			detail.UpstreamEndpoint, detail.UpstreamOrigin, detail.UpstreamTransport)
	}

	queryID, err := repo.InsertUsageEvents(ctx, []usage.Event{{
		InstanceID:        "default",
		EventKey:          "upstream-query-secret",
		RequestID:         "upstream-query-secret",
		Provider:          "anthropic",
		Model:             "claude-sonnet-4-5",
		UpstreamEndpoint:  "POST /v1/responses?api_key=sk-fixture-secret",
		UpstreamOrigin:    "https://relay.example.com?api_key=sk-fixture-secret",
		UpstreamTransport: usage.UpstreamTransportHTTP,
		TimestampMS:       time.Now().UnixMilli() + 1,
	}})
	if err != nil {
		t.Fatalf("insert query-bearing upstream target: %v", err)
	}
	queryDetail, err := repo.GetUsageEvent(ctx, queryID)
	if err != nil {
		t.Fatalf("get query usage event: %v", err)
	}
	if queryDetail.UpstreamEndpoint != "POST /v1/responses" || queryDetail.UpstreamOrigin != "https://relay.example.com" || queryDetail.UpstreamTransport != usage.UpstreamTransportHTTP {
		t.Fatalf("persisted query-stripped upstream target = (%q, %q, %q), want (POST /v1/responses, https://relay.example.com, http)",
			queryDetail.UpstreamEndpoint, queryDetail.UpstreamOrigin, queryDetail.UpstreamTransport)
	}
}

func derefString(value *string) string {
	if value == nil {
		return "<nil>"
	}
	return *value
}

func TestStreamFlagSurvivesPersistence(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	rawStreaming := `{"request_id":"req-streaming","stream":true,"provider":"openai","model":"m","tokens":{"total_tokens":1}}`
	rawNonStreaming := `{"request_id":"req-non-streaming","stream":false,"provider":"openai","model":"m","tokens":{"total_tokens":1}}`
	rawOmitted := `{"request_id":"req-omitted","provider":"openai","model":"m","tokens":{"total_tokens":1}}`

	evStream, err := usage.DecodeEvent(rawStreaming, "default", time.Now())
	if err != nil {
		t.Fatalf("decode streaming: %v", err)
	}
	evNonStream, err := usage.DecodeEvent(rawNonStreaming, "default", time.Now().Add(time.Millisecond))
	if err != nil {
		t.Fatalf("decode non-streaming: %v", err)
	}
	evOmitted, err := usage.DecodeEvent(rawOmitted, "default", time.Now().Add(2*time.Millisecond))
	if err != nil {
		t.Fatalf("decode omitted: %v", err)
	}

	if _, err := repo.InsertUsageEvents(context.Background(), []usage.Event{evStream, evNonStream, evOmitted}); err != nil {
		t.Fatalf("insert usage events: %v", err)
	}

	page, err := repo.ListUsageEvents(context.Background(), UsageEventFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list usage events: %v", err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(page.Items))
	}

	lookup := make(map[string]*bool)
	for _, item := range page.Items {
		lookup[item.RequestID] = item.Stream
		// Also verify GetUsageEvent reads it identically.
		got, errGet := repo.GetUsageEvent(context.Background(), item.ID)
		if errGet != nil {
			t.Fatalf("get usage event %d: %v", item.ID, errGet)
		}
		if (got.Stream == nil) != (item.Stream == nil) || (got.Stream != nil && *got.Stream != *item.Stream) {
			t.Fatalf("GetUsageEvent stream mismatch for %s: got %v, list had %v", item.RequestID, got.Stream, item.Stream)
		}
	}

	if s := lookup["req-streaming"]; s == nil || *s != true {
		t.Fatalf("req-streaming: want stream=true, got %v", s)
	}
	if s := lookup["req-non-streaming"]; s == nil || *s != false {
		t.Fatalf("req-non-streaming: want stream=false, got %v", s)
	}
	if s := lookup["req-omitted"]; s != nil {
		t.Fatalf("req-omitted: want stream=nil, got %v", *s)
	}
}

func TestFailureClassificationPersistenceAllowlist(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()
	for _, test := range []struct {
		name   string
		failed bool
		code   usage.FailureCode
		want   usage.FailureCode
	}{
		{"request-scoped", true, usage.FailureRequestScoped, usage.FailureRequestScoped},
		{"stream-truncated", true, usage.FailureStreamTruncated, usage.FailureStreamTruncated},
		{"forced-cooldown", true, usage.FailureForceCooldown, usage.FailureForceCooldown},
		{"absent", true, "", ""},
		{"unknown", true, "future_classification", ""},
		{"success", false, usage.FailureRequestScoped, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			event := usage.Event{InstanceID: "default", EventKey: test.name, RequestID: test.name,
				Failed: test.failed, FailCode: test.code, FailStatusCode: 400, FailBody: "request_scoped"}
			if _, err := repo.InsertUsageEvents(ctx, []usage.Event{event}); err != nil {
				t.Fatal(err)
			}
			page, err := repo.ListUsageEvents(ctx, UsageEventFilter{Limit: 1})
			if err != nil || len(page.Items) != 1 {
				t.Fatalf("list: %+v %v", page, err)
			}
			detail, err := repo.GetUsageEvent(ctx, page.Items[0].ID)
			if err != nil || detail.FailCode != test.want || detail.Failed != test.failed {
				t.Fatalf("stored classification: %+v %v, want %q", detail, err, test.want)
			}
			if !test.failed && (detail.FailStatusCode != 0 || detail.FailBody != "") {
				t.Fatalf("success kept failure evidence: %+v", detail)
			}
			if page.Items[0].FailCode != "" {
				t.Fatalf("list expanded failure detail: %+v", page.Items[0])
			}
		})
	}
}

// TestFailureDetailSurvivesIngestAndPersistence walks a failed record through
// decode and insert: the status and the upstream body are what make a failure
// diagnosable once CPA no longer holds a log file for it.
func TestFailureDetailSurvivesIngestAndPersistence(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	raw := `{"request_id":"fixture-failed-1","failed":true,"model":"fixture-model","timestamp":"2026-10-01T00:00:00Z",` +
		`"fail":{"status_code":502,"code":"force_cooldown","body":"{\"error\":{\"code\":\"server_is_overloaded\"}}"},` +
		`"response_headers":{"Cf-Ray":["fixture-ray-NRT"],"Set-Cookie":["fixture=1"],"Date":["now"]}}`
	event, err := usage.DecodeEvent(raw, "default", time.Now())
	if err != nil {
		t.Fatalf("decode usage payload: %v", err)
	}
	// A success must not inherit a failure detail through the persistence boundary.
	succeeded := event
	succeeded.EventKey, succeeded.RequestID, succeeded.Failed = "fixture-ok-1", "fixture-ok-1", false
	succeeded.TimestampMS++
	if _, err := repo.CommitUsageDecoded(context.Background(), []UsageDecoded{{Event: event}, {Event: succeeded}}); err != nil {
		t.Fatalf("commit usage events: %v", err)
	}
	page, err := repo.ListUsageEvents(context.Background(), UsageEventFilter{Limit: 5})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("list usage events: %v (%d rows)", err, len(page.Items))
	}
	if ok := page.Items[0]; ok.FailStatusCode != 0 || ok.FailBody != "" || ok.FailCode != "" {
		t.Fatalf("successful row carries failure detail: %d %q", ok.FailStatusCode, ok.FailBody)
	}
	// The list names the status; it does not read the body.
	if failed := page.Items[1]; failed.FailStatusCode != 502 || failed.FailBody != "" || failed.FailCode != "" {
		t.Fatalf("list failure = %d %q, want the status alone", failed.FailStatusCode, failed.FailBody)
	}
	detail, err := repo.GetUsageEvent(context.Background(), page.Items[1].ID)
	if err != nil {
		t.Fatalf("get usage event: %v", err)
	}
	if detail.FailStatusCode != 502 || detail.FailCode != usage.FailureForceCooldown || detail.FailBody != `{"error":{"code":"server_is_overloaded"}}` {
		t.Fatalf("stored failure = %d %q", detail.FailStatusCode, detail.FailBody)
	}
	// The header snapshot is read by the single-record view alone, already filtered.
	if detail.ResponseHeaders != `{"cf-ray":"fixture-ray-NRT"}` || page.Items[1].ResponseHeaders != "" {
		t.Fatalf("stored headers = %q, list carried %q", detail.ResponseHeaders, page.Items[1].ResponseHeaders)
	}
}
