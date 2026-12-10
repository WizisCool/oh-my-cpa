package pricing

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeStore mirrors the repository's write guards: an automatic write never
// replaces a custom row, and never replaces a row pinned to another model.
type fakeStore struct {
	mu            sync.Mutex
	prices        []ModelPrice
	channelPrices []ModelPrice
	providers     []CatalogProvider
	upserted      []ModelPrice
	applied       []ModelPrice
	deleted       []string
	saved         []SyncState
	models        map[string]string
	links         map[string]string
	upstream      []UpstreamModel
	channels      map[string]ChannelMultiplier
	state         SyncState
	stateKnown    bool
	reviews       map[string]string
	observed      map[string]ObservedModel
	listPrices    []ListPriceRecord
	listPricesAt  int64
}

func newFakeStore(models ...string) *fakeStore {
	store := &fakeStore{models: map[string]string{}, links: map[string]string{}, channels: map[string]ChannelMultiplier{}, reviews: map[string]string{}, observed: map[string]ObservedModel{}}
	for _, model := range models {
		store.models[model] = model
	}
	return store
}

func (s *fakeStore) ListModelPrices(context.Context) ([]ModelPrice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ModelPrice(nil), s.prices...), nil
}

func (s *fakeStore) ListPricingProviders(context.Context) ([]CatalogProvider, error) {
	return s.providers, nil
}

func (s *fakeStore) UpsertChannelModelPrice(_ context.Context, price ModelPrice) error {
	s.channelPrices = append(s.channelPrices, price)
	return nil
}

func (s *fakeStore) DeleteChannelModelPrice(_ context.Context, channel, model string) (bool, error) {
	for index, price := range s.channelPrices {
		if price.Channel == channel && price.Model == model {
			s.channelPrices = append(s.channelPrices[:index], s.channelPrices[index+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) UpsertModelPrices(_ context.Context, rows []ModelPrice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upserted = append(s.upserted, rows...)
	for _, row := range rows {
		if link, ok := s.links[row.Model]; ok && row.Source != SourceManual && link != row.UpstreamID {
			continue
		}
		s.putLocked(row, row.Source == SourceManual)
	}
	return nil
}

func (s *fakeStore) putLocked(row ModelPrice, force bool) {
	for i, p := range s.prices {
		if p.Model == row.Model {
			if force || p.Source != SourceManual {
				s.prices[i] = row
			}
			return
		}
	}
	s.prices = append(s.prices, row)
}

func (s *fakeStore) ApplyModelPrice(_ context.Context, row ModelPrice, link string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.applied = append(s.applied, row)
	s.putLocked(row, true)
	if link == "" {
		delete(s.links, row.Model)
	} else {
		s.links[row.Model] = link
	}
	return nil
}

func (s *fakeStore) ListModelLinks(context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]string, len(s.links))
	for model, link := range s.links {
		result[model] = link
	}
	return result, nil
}

func (s *fakeStore) DeleteModelPrice(_ context.Context, model string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleted = append(s.deleted, model)
	delete(s.links, model)
	for i, p := range s.prices {
		if p.Model == model {
			s.prices = append(s.prices[:i], s.prices[i+1:]...)
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) ListPricingModels(context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]string, len(s.models))
	for model, target := range s.models {
		result[model] = target
	}
	return result, nil
}

func (s *fakeStore) ReplacePricingModels(_ context.Context, models map[string]string, providers ...CatalogProvider) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.models = make(map[string]string, len(models))
	for model, target := range models {
		s.models[model] = target
	}
	var kept []ModelPrice
	var pruned int64
	for _, p := range s.prices {
		if _, ok := models[p.Model]; !ok && p.Source != SourceManual {
			pruned++
			s.deleted = append(s.deleted, p.Model)
			continue
		}
		kept = append(kept, p)
	}
	s.prices = kept
	return pruned, nil
}

func (s *fakeStore) ReplaceUpstreamCatalog(_ context.Context, models []UpstreamModel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upstream = append([]UpstreamModel(nil), models...)
	return nil
}

func (s *fakeStore) ListUpstreamCatalog(context.Context) ([]UpstreamModel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]UpstreamModel(nil), s.upstream...), nil
}

func (s *fakeStore) GetPricingSyncState(context.Context, string) (SyncState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stateKnown {
		return SyncState{}, sql.ErrNoRows
	}
	return s.state, nil
}

func (s *fakeStore) SavePricingSyncState(_ context.Context, state SyncState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved = append(s.saved, state)
	s.state = state
	s.stateKnown = true
	return nil
}

func (s *fakeStore) UpdatePricingSyncSchedule(_ context.Context, _ string, intervalHours int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.AutoSyncIntervalHours = intervalHours
	s.stateKnown = true
	return nil
}

func (s *fakeStore) ListChannelMultipliers(context.Context) ([]ChannelMultiplier, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make([]ChannelMultiplier, 0, len(s.channels))
	for _, channel := range s.channels {
		result = append(result, channel)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Channel < result[j].Channel })
	return result, nil
}

func (s *fakeStore) UpsertChannelMultiplier(_ context.Context, channel ChannelMultiplier) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.channels[channel.Channel] = channel
	return nil
}

func (s *fakeStore) DeleteChannelMultiplier(_ context.Context, channel string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.channels[channel]
	delete(s.channels, channel)
	return ok, nil
}

func (s *fakeStore) ListMatchReviews(context.Context) (map[string]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result := make(map[string]string, len(s.reviews))
	for model, upstream := range s.reviews {
		result[model] = upstream
	}
	return result, nil
}

func (s *fakeStore) SaveMatchReview(_ context.Context, model, upstreamID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if upstreamID == "" {
		delete(s.reviews, model)
	} else {
		s.reviews[model] = upstreamID
	}
	return nil
}

func (s *fakeStore) HasObservedModel(_ context.Context, model string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.observed[model]
	return ok, nil
}

func (s *fakeStore) HasObservedChannelModel(_ context.Context, channel, model string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	obs, ok := s.observed[model]
	if !ok {
		return false, nil
	}
	for _, item := range obs.Channels {
		if item == channel {
			return true, nil
		}
	}
	return false, nil
}

func (s *fakeStore) ListObservedPricingModels(_ context.Context, _ int64) (map[string]ObservedModel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]ObservedModel, len(s.observed))
	for k, v := range s.observed {
		v.Channels = append([]string(nil), v.Channels...)
		out[k] = v
	}
	return out, nil
}

func (s *fakeStore) price(model string) (ModelPrice, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.prices {
		if p.Model == model {
			return p, true
		}
	}
	return ModelPrice{}, false
}

type fakeFetcher struct {
	mu      sync.Mutex
	catalog Catalog
	err     error
	calls   int
}

func (f *fakeFetcher) Fetch(context.Context) (Catalog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.catalog, f.err
}

type fakeModelLister struct {
	models []string
	err    error
}

func (f *fakeModelLister) ListConfiguredModels(context.Context) ([]string, error) {
	return f.models, f.err
}

type catalogLister struct {
	models map[string]string
	calls  int
}

func (l *catalogLister) ListConfiguredModels(context.Context) ([]string, error) {
	panic("rich catalog must be preferred")
}

func (l *catalogLister) ListConfiguredModelCatalog(context.Context) (map[string]string, error) {
	l.calls++
	return l.models, nil
}

func TestSyncCreatesAutoRowsAndProtectsCustom(t *testing.T) {
	store := newFakeStore("claude-opus-5.5", "glm-5.3", "totally-unknown-model")
	store.prices = []ModelPrice{
		{Model: "claude-opus-5.5", PromptPricePer1M: 1, PriceMultiplier: 2, Source: SourceOpenRouter},
		{Model: "glm-5.3", PromptPricePer1M: 99, PriceMultiplier: 1, Source: SourceManual},
	}
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	result, err := service.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Matched != 2 || result.Unmatched != 1 || result.Updated != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	opus, _ := store.price("claude-opus-5.5")
	if opus.PromptPricePer1M != 4 || opus.PriceMultiplier != 2 || opus.UpstreamID != "anthropic/claude-opus-5.5" || opus.MatchKind != MatchExact {
		t.Fatalf("auto row not refreshed or multiplier lost: %+v", opus)
	}
	glm, _ := store.price("glm-5.3")
	if glm.PromptPricePer1M != 99 || glm.Source != SourceManual {
		t.Fatalf("custom row was overwritten: %+v", glm)
	}
	if len(store.upstream) == 0 {
		t.Fatal("the downloaded snapshot was not stored for the picker")
	}
	if store.state.Source != SourceOpenRouter || store.state.LastSuccessAtMS == nil {
		t.Fatalf("sync state: %+v", store.state)
	}
}

// A legacy models.dev row stays until a sync can replace it, and then records
// OpenRouter as its source.
func TestSyncReplacesLegacyRowsOnlyWhenMatched(t *testing.T) {
	store := newFakeStore("claude-opus-5.5", "legacy-only")
	store.prices = []ModelPrice{
		{Model: "claude-opus-5.5", PromptPricePer1M: 1, PriceMultiplier: 1, Source: SourceModelsDev},
		{Model: "legacy-only", PromptPricePer1M: 7, PriceMultiplier: 1, Source: SourceModelsDev},
	}
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	opus, _ := store.price("claude-opus-5.5")
	if opus.Source != SourceOpenRouter {
		t.Fatalf("matched legacy row not replaced: %+v", opus)
	}
	legacy, _ := store.price("legacy-only")
	if legacy.Source != SourceModelsDev || legacy.PromptPricePer1M != 7 {
		t.Fatalf("unmatched legacy row lost its rate: %+v", legacy)
	}
}

func TestSyncFailureKeepsLastGoodPrices(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	service := NewService(store, &fakeFetcher{err: errors.New("network down")}, nil)
	if _, err := service.SyncOnce(context.Background()); err == nil {
		t.Fatal("expected fetch failure")
	}
	if len(store.upserted) != 0 {
		t.Fatalf("failed sync must not write prices: %+v", store.upserted)
	}
	if !strings.Contains(store.state.LastError, "network down") {
		t.Fatalf("failure not recorded: %+v", store.state)
	}
	if len(store.saved) != 1 || store.saved[0].LastSuccessAtMS != nil {
		t.Fatalf("failure must not fake success: %+v", store.saved)
	}
}

func TestSyncPrunesAutoRowsOutsideCatalog(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	store.prices = []ModelPrice{
		{Model: "stale/catalog-model", PromptPricePer1M: 1, PriceMultiplier: 1, Source: SourceOpenRouter},
		{Model: "manual-keep", PromptPricePer1M: 5, PriceMultiplier: 1, Source: SourceManual},
	}
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	service.SetModelLister(&fakeModelLister{models: []string{"claude-opus-5.5"}})
	result, err := service.SyncOnce(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if result.Pruned != 1 || len(store.deleted) != 1 || store.deleted[0] != "stale/catalog-model" {
		t.Fatalf("stale auto row not pruned: %+v deleted=%v", result, store.deleted)
	}
	if _, ok := store.price("manual-keep"); !ok {
		t.Fatal("custom row must survive pruning")
	}
}

// A second sync with unchanged upstream data writes identical rows, so the
// version trigger has nothing to record.
func TestSyncIsIdempotent(t *testing.T) {
	store := newFakeStore("claude-sonnet-4.5", "tencent-hy3")
	store.models["tencent-hy3"] = "hy3"
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := append([]ModelPrice(nil), store.prices...)
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i, row := range store.prices {
		a, _ := EncodeTiers(first[i].Tiers)
		b, _ := EncodeTiers(row.Tiers)
		if a != b || row.PromptPricePer1M != first[i].PromptPricePer1M || row.UpstreamID != first[i].UpstreamID {
			t.Fatalf("second sync changed %s:\n%+v\n%+v", row.Model, first[i], row)
		}
	}
}

func TestLinkedModelFollowsPin(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	row, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: ModeLinked, UpstreamID: "anthropic/claude-sonnet-5", Multiplier: 1})
	if err != nil {
		t.Fatal(err)
	}
	if row.UpstreamID != "anthropic/claude-sonnet-5" || row.MatchKind != MatchLinked || row.PromptPricePer1M != 2 {
		t.Fatalf("link not applied: %+v", row)
	}
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	after, _ := store.price("claude-opus-5.5")
	if after.UpstreamID != "anthropic/claude-sonnet-5" {
		t.Fatalf("sync replaced a pinned model with its own match: %+v", after)
	}
	prices, _ := service.ListPrices(context.Background())
	if len(prices) != 1 || prices[0].Mode != ModeLinked {
		t.Fatalf("mode not derived: %+v", prices)
	}
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: ModeLinked, UpstreamID: "nobody/nothing"}); !errors.Is(err, ErrUpstreamNotFound) {
		t.Fatalf("unknown pin accepted: %v", err)
	}
}

func TestModeSwitchesAreSingleWrites(t *testing.T) {
	store := newFakeStore("claude-opus-5.5", "gpt-5.4-mini-high")
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	custom := ModelPrice{PromptPricePer1M: 1, CompletionPer1M: 2, Tiers: []PriceTier{{MinPromptTokens: 1000, PromptPricePer1M: ptr(3.0)}}}
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: ModeCustom, Price: custom, Multiplier: 1}); err != nil {
		t.Fatal(err)
	}
	row, _ := store.price("claude-opus-5.5")
	if row.Source != SourceManual || row.PromptPricePer1M != 1 || len(row.Tiers) != 1 {
		t.Fatalf("custom not stored: %+v", row)
	}
	// Back to automatic: the custom row is replaced in one write.
	applied := len(store.applied)
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: ModeAuto}); err != nil {
		t.Fatal(err)
	}
	row, _ = store.price("claude-opus-5.5")
	if row.Source != SourceOpenRouter || row.PromptPricePer1M != 4 || len(store.applied) != applied+1 {
		t.Fatalf("auto switch: %+v", row)
	}
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "gpt-5.4-mini-high", Mode: ModeAuto}); !errors.Is(err, ErrNoAutomaticMatch) {
		t.Fatalf("an unmatched auto switch must be refused: %v", err)
	}
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "not-configured", Mode: ModeCustom, Price: custom}); !errors.Is(err, ErrModelNotInCatalog) {
		t.Fatalf("a model outside the catalog was priced: %v", err)
	}
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: "bogus"}); !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("an unknown mode was accepted: %v", err)
	}
}

// An operator link set while the download is in flight is re-read under the
// write lock, so the sync cannot overwrite it with its own match.
func TestSyncHonoursLinkSetDuringDownload(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	catalog := loadFixtureCatalog(t)
	store.upstream = catalog.Models
	fetcher := &blockingFetcher{catalog: catalog, started: make(chan struct{}), release: make(chan struct{})}
	service := NewService(store, fetcher, nil)
	done := make(chan error, 1)
	go func() {
		_, err := service.SyncOnce(context.Background())
		done <- err
	}()
	<-fetcher.started
	if _, err := service.SetModelMode(context.Background(), ModeChange{Model: "claude-opus-5.5", Mode: ModeLinked, UpstreamID: "anthropic/claude-sonnet-5"}); err != nil {
		t.Fatal(err)
	}
	close(fetcher.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	row, _ := store.price("claude-opus-5.5")
	if row.UpstreamID != "anthropic/claude-sonnet-5" {
		t.Fatalf("sync overwrote a link set during its download: %+v", row)
	}
}

type blockingFetcher struct {
	catalog          Catalog
	started, release chan struct{}
	once             sync.Once
	calls            int
}

func (f *blockingFetcher) Fetch(ctx context.Context) (Catalog, error) {
	f.calls++
	f.once.Do(func() {
		close(f.started)
		select {
		case <-f.release:
		case <-ctx.Done():
		}
	})
	return f.catalog, ctx.Err()
}

func TestCatalogSyncRejectsEmptyAuthoritativeSnapshot(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	store.prices = []ModelPrice{{Model: "claude-opus-5.5", PromptPricePer1M: 2, PriceMultiplier: 1, Source: SourceOpenRouter}}
	svc := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	svc.SetModelLister(&catalogLister{models: map[string]string{}})
	if _, err := svc.SyncOnce(context.Background()); err == nil {
		t.Fatal("empty catalog snapshot was accepted")
	}
	if len(store.models) != 1 || len(store.prices) != 1 || store.prices[0].PromptPricePer1M != 2 {
		t.Fatalf("empty snapshot pruned the previous catalog or prices: %v %+v", store.models, store.prices)
	}
}

func TestAliasPricingAndCatalogReadsAreLocal(t *testing.T) {
	store := newFakeStore()
	lister := &catalogLister{models: map[string]string{"my-friendly-alias": "claude-opus-5.5", "conflicting-alias": ""}}
	fetcher := &fakeFetcher{catalog: loadFixtureCatalog(t)}
	svc := NewService(store, fetcher, nil)
	svc.SetModelLister(lister)
	if _, err := svc.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	alias, ok := store.price("my-friendly-alias")
	if !ok || alias.PromptPricePer1M != 4 {
		t.Fatalf("wrong alias price: %+v", store.prices)
	}
	for i := 0; i < 10; i++ {
		if _, err := svc.ListPrices(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.UsedUnpricedModels(context.Background(), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Suggestions(context.Background(), "conflicting-alias", 3); err != nil {
			t.Fatal(err)
		}
		if _, err := svc.StoredCatalog(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if lister.calls != 1 || fetcher.calls != 1 {
		t.Fatalf("console reads reached CPA %d times and OpenRouter %d times", lister.calls, fetcher.calls)
	}
}

// A new CPA model found by catalog reconciliation is priced from the stored
// snapshot without waiting for the next scheduled download.
func TestNewModelPricedFromStoredSnapshot(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	store.upstream = loadFixtureCatalog(t).Models
	fetcher := &fakeFetcher{err: errors.New("offline")}
	svc := NewService(store, fetcher, nil)
	svc.SetModelLister(&fakeModelLister{models: []string{"claude-opus-5.5", "glm-5.3"}})
	if _, err := svc.syncOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.price("glm-5.3"); !ok || fetcher.calls != 0 {
		t.Fatalf("new model not priced offline (fetches=%d): %+v", fetcher.calls, store.prices)
	}
}

func TestConfigChangeDuringSyncIsReconciled(t *testing.T) {
	store := newFakeStore()
	fetcher := &blockingFetcher{catalog: loadFixtureCatalog(t), started: make(chan struct{}), release: make(chan struct{})}
	lister := &changingLister{}
	svc := NewService(store, fetcher, nil)
	svc.SetModelLister(lister)
	svc.NotifyModelsChanged()
	select {
	case <-fetcher.started:
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not start")
	}
	for i := 0; i < 20; i++ {
		svc.NotifyModelsChanged()
	}
	close(fetcher.release)
	deadline := time.Now().Add(3 * time.Second)
	for svc.IsRunning() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if svc.IsRunning() {
		t.Fatal("sync never finished")
	}
	if lister.calls != 2 || fetcher.calls != 1 {
		t.Fatalf("notification lost/not coalesced or catalog refetched: catalog=%d fetch=%d", lister.calls, fetcher.calls)
	}
	if _, ok := store.models["claude-sonnet-5"]; !ok || len(store.models) != 1 {
		t.Fatalf("last config not applied: %v", store.models)
	}
}

type changingLister struct{ calls int }

func (l *changingLister) ListConfiguredModels(context.Context) ([]string, error) {
	l.calls++
	if l.calls == 1 {
		return []string{"claude-opus-5.5"}, nil
	}
	return []string{"claude-sonnet-5"}, nil
}

func TestSuggestionsLeadWithTheAutomaticMatch(t *testing.T) {
	store := newFakeStore("claude-opus-5.5", "gpt-5.4-mini-high")
	store.upstream = loadFixtureCatalog(t).Models
	svc := NewService(store, &fakeFetcher{}, nil)
	matched, err := svc.Suggestions(context.Background(), "claude-opus-5.5", 3)
	if err != nil || len(matched) == 0 || matched[0].ID != "anthropic/claude-opus-5.5" {
		t.Fatalf("matched suggestions: %+v %v", matched, err)
	}
	if match, ok, err := svc.AutomaticMatch(context.Background(), "claude-opus-5.5"); err != nil || !ok || match.Model.ID != "anthropic/claude-opus-5.5" {
		t.Fatalf("automatic match: %+v %v %v", match, ok, err)
	}
	if _, ok, _ := svc.AutomaticMatch(context.Background(), "gpt-5.4-mini-high"); ok {
		t.Fatal("a resembling model must not match automatically")
	}
	resembling, _ := svc.Suggestions(context.Background(), "gpt-5.4-mini-high", 3)
	if len(resembling) == 0 || resembling[0].ID != "openai/gpt-5.4-mini" {
		t.Fatalf("resembling suggestions: %+v", resembling)
	}
}

func TestChannelMultipliers(t *testing.T) {
	store := newFakeStore()
	svc := NewService(store, &fakeFetcher{}, nil)
	if _, err := svc.SetChannel(context.Background(), ChannelMultiplier{Channel: " relay ", Multiplier: 0.3, Note: "resells at 30%"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []ChannelMultiplier{{Channel: "", Multiplier: 1}, {Channel: "x", Multiplier: 0}, {Channel: "x", Multiplier: 101}} {
		if _, err := svc.SetChannel(context.Background(), bad); err == nil {
			t.Fatalf("invalid channel accepted: %+v", bad)
		}
	}
	channels, _ := svc.ListChannels(context.Background())
	if len(channels) != 1 || channels[0].Channel != "relay" || channels[0].Multiplier != 0.3 {
		t.Fatalf("channels: %+v", channels)
	}
	if deleted, _ := svc.DeleteChannel(context.Background(), "relay"); !deleted {
		t.Fatal("channel not deleted")
	}
}

func TestSyncStateViewNeverSynced(t *testing.T) {
	service := NewService(newFakeStore(), &fakeFetcher{}, nil)
	state, known, err := service.SyncStateView(context.Background())
	if err != nil || known {
		t.Fatalf("unexpected: state=%+v known=%v err=%v", state, known, err)
	}
	if state.Source != SourceOpenRouter || state.AutoSyncIntervalHours != 24 {
		t.Fatalf("defaults: %+v", state)
	}
}

func TestTriggerSyncRunsOnce(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if !service.TriggerSync() {
		t.Fatal("first trigger should start")
	}
	if service.TriggerSync() {
		t.Fatal("second concurrent trigger should be refused")
	}
	deadline := time.Now().Add(2 * time.Second)
	for service.IsRunning() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := store.price("claude-opus-5.5"); !ok {
		t.Fatal("background sync never wrote prices")
	}
}

func TestUsedUnpricedModelsHonoursLimit(t *testing.T) {
	store := newFakeStore("a-model", "b-model", "c-model")
	service := NewService(store, &fakeFetcher{}, nil)
	unpriced, err := service.UsedUnpricedModels(context.Background(), 2)
	if err != nil || len(unpriced) != 2 || unpriced[0] != "a-model" {
		t.Fatalf("unpriced: %v %v", unpriced, err)
	}
}

func TestCatalogReconciliationPreservesFailedRefresh(t *testing.T) {
	store := newFakeStore("glm-5.3")
	store.upstream = loadFixtureCatalog(t).Models
	store.state = SyncState{Source: SourceOpenRouter, LastError: "upstream unavailable"}
	store.stateKnown = true
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.syncOnce(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if len(store.saved) != 0 || store.state.LastError != "upstream unavailable" {
		t.Fatalf("local reconciliation erased upstream failure: %+v", store.state)
	}
	if _, err := service.SyncOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if store.state.LastError != "" || store.state.LastSuccessAtMS == nil {
		t.Fatalf("successful refresh did not clear failure: %+v", store.state)
	}
}

func TestSuggestionsReuseLocalCatalog(t *testing.T) {
	store := newFakeStore("glm-5.3")
	store.upstream = loadFixtureCatalog(t).Models
	service := NewService(store, &fakeFetcher{err: errors.New("offline")}, nil)
	first, err := service.Suggestions(context.Background(), "glm-5.3", 3)
	if err != nil || len(first) == 0 {
		t.Fatalf("first suggestions: %v %v", first, err)
	}
	store.upstream = nil
	second, err := service.Suggestions(context.Background(), "glm-5.3", 3)
	if err != nil || len(second) != len(first) || second[0].ID != first[0].ID {
		t.Fatalf("cached suggestions lost: %v %v", second, err)
	}
}

// A custom price set while OpenRouter did not list the model is offered the
// match once a later sync brings it, until the operator acts on it; a price
// chosen while a match already existed is not questioned.
func TestCandidatesAnnounceMatchesThatAppearLater(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("brand-new-model", "claude-opus-5.5")
	fixture := loadFixtureCatalog(t)
	fetcher := &fakeFetcher{catalog: fixture}
	service := NewService(store, fetcher, nil)
	if _, err := service.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	custom := ModelPrice{PromptPricePer1M: 1, CompletionPer1M: 2}
	for _, model := range []string{"brand-new-model", "claude-opus-5.5"} {
		if _, err := service.SetModelMode(ctx, ModeChange{Model: model, Mode: ModeCustom, Price: custom, Multiplier: 1}); err != nil {
			t.Fatal(err)
		}
	}
	candidates := func() map[string]Candidate {
		t.Helper()
		prices, err := service.ListPrices(ctx)
		if err != nil {
			t.Fatal(err)
		}
		found, err := service.Candidates(ctx, prices)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	if found := candidates(); len(found) != 0 {
		t.Fatalf("a deliberate override or a model OpenRouter does not list was questioned: %+v", found)
	}

	added := UpstreamModel{ID: "vendor/brand-new-model", CanonicalSlug: "vendor/brand-new-model", Name: "Brand New",
		PromptPricePer1M: 3, CompletionPer1M: 6, CacheReadPer1M: 3, CacheWritePer1M: 3}
	fetcher.mu.Lock()
	fetcher.catalog = NewCatalog(append(append([]UpstreamModel(nil), fixture.Models...), added), fixture.FetchedAt)
	fetcher.mu.Unlock()
	if _, err := service.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := store.price("brand-new-model"); row.Source != SourceManual {
		t.Fatalf("the sync replaced the custom price: %+v", row)
	}
	found := candidates()
	if candidate, ok := found["brand-new-model"]; !ok || candidate.Kind != CandidateAutomatic || candidate.Model.ID != added.ID {
		t.Fatalf("the new match was not announced: %+v", found)
	}
	if _, ok := found["claude-opus-5.5"]; ok {
		t.Fatalf("an acknowledged match was announced again: %+v", found)
	}

	if err := service.DismissCandidate(ctx, "brand-new-model", added.ID); err != nil {
		t.Fatal(err)
	}
	if found := candidates(); len(found) != 0 {
		t.Fatalf("a dismissed match was announced again: %+v", found)
	}
	if err := service.DismissCandidate(ctx, "brand-new-model", ""); !errors.Is(err, ErrInvalidReview) {
		t.Fatalf("an empty dismissal was accepted: %v", err)
	}

	// Following the match clears the record, so a later custom price starts over.
	if _, err := service.SetModelMode(ctx, ModeChange{Model: "brand-new-model", Mode: ModeAuto}); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.reviews["brand-new-model"]; ok {
		t.Fatal("an automatic price kept a review record")
	}
}

// A linked price is only offered an automatic match other than its pin.
func TestLinkedCandidatesIgnoreTheirOwnPin(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("claude-opus-5.5")
	service := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	if _, err := service.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	match, ok, err := service.AutomaticMatch(ctx, "claude-opus-5.5")
	if err != nil || !ok {
		t.Fatalf("fixture lost its match: %v", err)
	}
	if _, err := service.SetModelMode(ctx, ModeChange{Model: "claude-opus-5.5", Mode: ModeLinked, UpstreamID: match.Model.ID, Multiplier: 1}); err != nil {
		t.Fatal(err)
	}
	store.reviews = map[string]string{}
	prices, _ := service.ListPrices(ctx)
	if found, err := service.Candidates(ctx, prices); err != nil || len(found) != 0 {
		t.Fatalf("a link to the automatic match was offered itself: %+v, %v", found, err)
	}
	if _, err := service.SetModelMode(ctx, ModeChange{Model: "claude-opus-5.5", Mode: ModeLinked, UpstreamID: "anthropic/claude-sonnet-5", Multiplier: 1}); err != nil {
		t.Fatal(err)
	}
	store.reviews = map[string]string{}
	prices, _ = service.ListPrices(ctx)
	found, err := service.Candidates(ctx, prices)
	if err != nil || found["claude-opus-5.5"].Model.ID != match.Model.ID || found["claude-opus-5.5"].Kind != CandidateAutomatic {
		t.Fatalf("a link away from the automatic match was not offered it: %+v, %v", found, err)
	}
}

func TestImageCatalogSyncPreservesOperatorPricesAndOffersAutomaticMatch(t *testing.T) {
	ctx := context.Background()
	for _, mode := range []string{ModeAuto, ModeLinked, ModeCustom} {
		t.Run(mode, func(t *testing.T) {
			store := newFakeStore("gpt-image-2")
			catalog := loadFixtureCatalog(t)
			chat, ok := catalog.Lookup("openai/gpt-5.4-image-2")
			if !ok {
				t.Fatal("chat image model missing from fixture")
			}
			fetcher := &fakeFetcher{catalog: NewCatalog([]UpstreamModel{chat}, catalog.FetchedAt)}
			service := NewService(store, fetcher, nil)
			if _, err := service.SyncOnce(ctx); err != nil {
				t.Fatal(err)
			}
			switch mode {
			case ModeLinked:
				if _, err := service.SetModelMode(ctx, ModeChange{Model: "gpt-image-2", Mode: mode, UpstreamID: chat.ID, Multiplier: 1}); err != nil {
					t.Fatal(err)
				}
			case ModeCustom:
				if _, err := service.SetModelMode(ctx, ModeChange{Model: "gpt-image-2", Mode: mode,
					Price: ModelPrice{PromptPricePer1M: 5, CompletionPer1M: 17}, Multiplier: 1}); err != nil {
					t.Fatal(err)
				}
			}
			fetcher.catalog = catalog
			if _, err := service.SyncOnce(ctx); err != nil {
				t.Fatal(err)
			}
			row, ok := store.price("gpt-image-2")
			if !ok {
				t.Fatal("image model has no price after sync")
			}
			switch mode {
			case ModeAuto:
				if row.UpstreamID != "openai/gpt-image-2" || row.CompletionPer1M != 30 || row.MatchKind != MatchExact {
					t.Fatalf("image model did not receive its automatic image price: %+v", row)
				}
			case ModeLinked:
				if row.UpstreamID != chat.ID || row.CompletionPer1M != 15 || store.links[row.Model] != chat.ID {
					t.Fatalf("sync replaced the operator's pin: %+v", row)
				}
			case ModeCustom:
				if row.Source != SourceManual || row.PromptPricePer1M != 5 || row.CompletionPer1M != 17 {
					t.Fatalf("sync replaced custom rates: %+v", row)
				}
			}
			prices, err := service.ListPrices(ctx)
			if err != nil {
				t.Fatal(err)
			}
			candidates, err := service.Candidates(ctx, prices)
			if err != nil {
				t.Fatal(err)
			}
			if mode == ModeAuto {
				if len(candidates) != 0 {
					t.Fatalf("automatic price has a candidate: %+v", candidates)
				}
				return
			}
			candidate, ok := candidates["gpt-image-2"]
			if !ok || candidate.Kind != CandidateAutomatic || candidate.Model.ID != "openai/gpt-image-2" || candidate.Model.CompletionPer1M != 30 {
				t.Fatalf("correct image price was not offered for review: %+v", candidates)
			}
		})
	}
}

func TestServiceMatchMetadataIsLocalAndDegradesGracefully(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("gpt-5.4-mini-high")
	fetcher := &fakeFetcher{err: errors.New("network must not be called")}
	svc := NewService(store, fetcher, nil)

	// Cold start before first sync: empty map, zero outbound calls.
	cold := svc.MatchMetadata(ctx, []string{"gpt-5.4-mini-high", "claude-opus-5.5"})
	if len(cold) != 0 || fetcher.calls != 0 {
		t.Fatalf("cold start match = %+v, fetch calls = %d", cold, fetcher.calls)
	}

	// Populate stored catalog directly (without fetcher); lookup succeeds offline.
	store.upstream = loadFixtureCatalog(t).Models
	resolved := svc.MatchMetadata(ctx, []string{"gpt-5.4-mini-high", "gpt-5.4-mini:free", "unknown-model", ""})
	if fetcher.calls != 0 {
		t.Fatalf("MatchMetadata triggered %d outbound fetches", fetcher.calls)
	}
	if resolved["gpt-5.4-mini-high"].ID != "openai/gpt-5.4-mini" || resolved["gpt-5.4-mini:free"].ID != "openai/gpt-5.4-mini" {
		t.Fatalf("unexpected resolved metadata: %+v", resolved)
	}
	if _, exists := resolved["unknown-model"]; exists {
		t.Fatalf("unknown model unexpectedly resolved: %+v", resolved)
	}
}

func TestObservedExecutionModelsArePriceableScopedAndSynced(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("gemini-4-hydrogen-xhigh")
	store.providers = []CatalogProvider{{ID: "oauth:antigravity", Family: "antigravity", Name: "antigravity", Channel: "antigravity", IsOAuth: true, Models: []string{"gemini-4-hydrogen-xhigh"}}}
	store.observed = map[string]ObservedModel{
		"gemini-4-hydrogen-high": {Model: "gemini-4-hydrogen-high", HasUnpriced: true, HasRecentUsage: true, Channels: []string{"antigravity"}},
		"claude-opus-5.5":        {Model: "claude-opus-5.5", HasUnpriced: true, HasRecentUsage: true, Channels: []string{"claude"}},
		"retired-priced-only":    {Model: "retired-priced-only", HasUnpriced: false, HasRecentUsage: true, Channels: []string{"qoder"}},
	}
	fixture := loadFixtureCatalog(t)
	hydrogen := UpstreamModel{ID: "google/gemini-4-hydrogen", CanonicalSlug: "google/gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Author: "google", PromptPricePer1M: 1.5, CompletionPer1M: 7.5, CacheReadPer1M: 0.075, CacheWritePer1M: 0.083333}
	models := append(append([]UpstreamModel(nil), fixture.Models...), hydrogen)
	fetcher := &fakeFetcher{catalog: NewCatalog(models, fixture.FetchedAt)}
	svc := NewService(store, fetcher, nil)

	// Unpriced observed models appear, while a retired model with no unpriced rows does not.
	unpriced, err := svc.UsedUnpricedModels(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(unpriced, ",") != "claude-opus-5.5,gemini-4-hydrogen-high,gemini-4-hydrogen-xhigh" {
		t.Fatalf("unpriced = %v", unpriced)
	}

	// Sync auto-prices auto-matchable observed models (claude-opus-5.5), never effort-suffixed ones.
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok := store.price("claude-opus-5.5"); !ok {
		t.Fatal("auto-matchable observed model was not priced during sync")
	}
	if _, ok := store.price("gemini-4-hydrogen-high"); ok {
		t.Fatal("effort-suffixed observed model must not be auto-matched")
	}

	// Linking and channel-scoping the observed runtime variant succeed; unknown models/channels stay refused.
	linked, err := svc.SetModelMode(ctx, ModeChange{Model: "gemini-4-hydrogen-high", Mode: ModeLinked, UpstreamID: "google/gemini-4-hydrogen", Multiplier: 1})
	if err != nil || linked.Mode != ModeLinked || linked.PromptPricePer1M != 1.5 {
		t.Fatalf("linked observed model = %+v, err=%v", linked, err)
	}
	if _, err := svc.SetModelMode(ctx, ModeChange{Model: "gemini-4-hydrogen-high", Channel: "antigravity", Mode: ModeCustom, Price: ModelPrice{PromptPricePer1M: 2, CompletionPer1M: 8}, Multiplier: 1}); err != nil {
		t.Fatalf("channel override on observed model failed: %v", err)
	}
	if _, err := svc.SetModelMode(ctx, ModeChange{Model: "gemini-4-hydrogen-high", Channel: "wrong-channel", Mode: ModeCustom, Price: ModelPrice{PromptPricePer1M: 2, CompletionPer1M: 8}, Multiplier: 1}); !errors.Is(err, ErrModelNotInCatalog) {
		t.Fatalf("unobserved channel must still be refused: %v", err)
	}
	if _, err := svc.SetModelMode(ctx, ModeChange{Model: "never-seen-model", Mode: ModeCustom, Price: ModelPrice{PromptPricePer1M: 1, CompletionPer1M: 2}, Multiplier: 1}); !errors.Is(err, ErrModelNotInCatalog) {
		t.Fatalf("unobserved model must still be refused: %v", err)
	}

	// After unpriced rows are cleared, the priced observed model remains listed and keeps syncing upstream updates.
	obs := store.observed["gemini-4-hydrogen-high"]
	obs.HasUnpriced = false
	store.observed["gemini-4-hydrogen-high"] = obs

	listed, err := svc.ListPrices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	foundHigh := false
	for _, row := range listed {
		if row.Model == "gemini-4-hydrogen-high" && row.Mode == ModeLinked {
			foundHigh = true
		}
	}
	if !foundHigh {
		t.Fatalf("priced observed model missing from ListPrices: %+v", listed)
	}
	got, ok, err := svc.GetPrice(ctx, "gemini-4-hydrogen-high")
	if err != nil || !ok || got.UpstreamID != "google/gemini-4-hydrogen" {
		t.Fatalf("GetPrice = %+v, ok=%v, err=%v", got, ok, err)
	}

	// EffectiveProviders merges observed models into existing providers and synthesizes observed-only channels.
	providers, err := svc.EffectiveProviders(ctx, map[string]struct{}{
		"gemini-4-hydrogen-high": {},
		"claude-opus-5.5":        {},
	})
	if err != nil {
		t.Fatal(err)
	}
	var hasAntigravityHigh, hasObservedClaude bool
	for _, provider := range providers {
		if provider.ID == "oauth:antigravity" {
			for _, m := range provider.Models {
				if m == "gemini-4-hydrogen-high" {
					hasAntigravityHigh = true
				}
			}
		}
		if provider.ID == "observed:claude" && provider.Channel == "claude" && len(provider.Models) == 1 && provider.Models[0] == "claude-opus-5.5" {
			hasObservedClaude = true
		}
	}
	if !hasAntigravityHigh || !hasObservedClaude {
		t.Fatalf("EffectiveProviders = %+v", providers)
	}

	// Upstream rate change propagates to the linked observed model on next sync.
	hydrogen.PromptPricePer1M = 2.25
	updatedModels := append(append([]UpstreamModel(nil), fixture.Models...), hydrogen)
	fetcher.catalog = NewCatalog(updatedModels, fixture.FetchedAt)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if row, _ := store.price("gemini-4-hydrogen-high"); row.PromptPricePer1M != 2.25 {
		t.Fatalf("linked observed model was not refreshed by sync: %+v", row)
	}
}

type fakeEndpointFetcher struct {
	mu         sync.Mutex
	catalog    Catalog
	updates    map[string]UpstreamModel
	errs       map[string]error
	calls      []string
	listPrices *ListPriceCatalog
	listCalls  int
	listErr    error
}

func (f *fakeEndpointFetcher) FetchListPrices(context.Context) (ListPriceCatalog, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listCalls++
	if f.listErr != nil {
		return ListPriceCatalog{}, f.listErr
	}
	if f.listPrices == nil {
		return ListPriceCatalog{}, nil
	}
	return *f.listPrices, nil
}

func (f *fakeEndpointFetcher) Fetch(context.Context) (Catalog, error) {
	return f.catalog, nil
}

func (f *fakeEndpointFetcher) FetchModelEndpoints(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, model.ID)
	if err := f.errs[model.ID]; err != nil {
		return model, false, err
	}
	if updated, ok := f.updates[model.ID]; ok {
		return updated, true, nil
	}
	return model, false, nil
}

func (s *fakeStore) ReplaceListPriceCatalog(_ context.Context, records []ListPriceRecord, fetchedAtMS int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listPrices = append([]ListPriceRecord(nil), records...)
	s.listPricesAt = fetchedAtMS
	return nil
}

func (s *fakeStore) ListListPriceCatalog(context.Context) ([]ListPriceRecord, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ListPriceRecord(nil), s.listPrices...), s.listPricesAt, nil
}

func (s *fakeStore) UpdateUpstreamCatalogModel(_ context.Context, model UpstreamModel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.upstream {
		if s.upstream[i].ID == model.ID {
			s.upstream[i] = model
			return nil
		}
	}
	return nil
}

func TestSyncEnrichesMatchedAndSuggestedEndpointsWithoutFetchingWholeCatalog(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4.1-flash", "kimi-k3.1-pro-high", "glm-5.4")
	baseCatalog := NewCatalog([]UpstreamModel{
		{ID: "deepseek/deepseek-v4.1-flash", Author: "deepseek", Name: "DeepSeek V4.1 Flash", PromptPricePer1M: 0.051, CompletionPer1M: 0.48, CacheReadPer1M: 0.018, CacheWritePer1M: 0.051},
		{ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro", PromptPricePer1M: 0.2403, CompletionPer1M: 8.1523, CacheReadPer1M: 0.2, CacheWritePer1M: 0.2403},
		{ID: "z-ai/glm-5.4", Author: "z-ai", Name: "GLM 5.4", PromptPricePer1M: 1.2, CompletionPer1M: 4.0, CacheReadPer1M: 0.1, CacheWritePer1M: 1.2},
		{ID: "unused/never-configured", Author: "unused", Name: "Unused Model", PromptPricePer1M: 9.9, CompletionPer1M: 19.9},
	}, time.Now())
	fetcher := &fakeEndpointFetcher{
		catalog: baseCatalog,
		updates: map[string]UpstreamModel{
			"deepseek/deepseek-v4.1-flash": {
				ID: "deepseek/deepseek-v4.1-flash", Author: "deepseek", Name: "DeepSeek V4.1 Flash",
				PromptPricePer1M: 0.3, CompletionPer1M: 1.2, CacheReadPer1M: 0.03, CacheWritePer1M: 0.3,
				EndpointProvider: "Together", EndpointTag: "together",
			},
			"moonshotai/kimi-k3.1-pro": {
				ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
				PromptPricePer1M: 2.0, CompletionPer1M: 10.0, CacheReadPer1M: 0.2, CacheWritePer1M: 2.0,
				EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4",
			},
		},
		// A single endpoint failure must fall back cleanly to the model-level catalog entry.
		errs: map[string]error{"z-ai/glm-5.4": errors.New("temporary 503")},
	}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}

	// Only matched + top-suggested models are queried; the unused catalog model is never fetched.
	sort.Strings(fetcher.calls)
	wantCalls := []string{"deepseek/deepseek-v4.1-flash", "moonshotai/kimi-k3.1-pro", "z-ai/glm-5.4"}
	if strings.Join(fetcher.calls, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("endpoint calls = %v, want %v", fetcher.calls, wantCalls)
	}

	ds, _ := store.price("deepseek-v4.1-flash")
	if ds.PromptPricePer1M != 0.3 || ds.CompletionPer1M != 1.2 || ds.EndpointProvider != "Together" || ds.EndpointTag != "together" {
		t.Fatalf("deepseek-v4.1-flash price = %+v", ds)
	}
	glm, _ := store.price("glm-5.4")
	if glm.PromptPricePer1M != 1.2 || glm.EndpointProvider != "" {
		t.Fatalf("failed endpoint lookup must fall back to catalog price: %+v", glm)
	}

	// Suggestions and AutomaticMatch read the enriched snapshot from storage.
	suggestions, err := svc.Suggestions(ctx, "kimi-k3.1-pro-high", 2)
	if err != nil || len(suggestions) == 0 || suggestions[0].PromptPricePer1M != 2.0 || suggestions[0].EndpointProvider != "Moonshot AI" {
		t.Fatalf("enriched suggestion = %+v (%v)", suggestions, err)
	}
	match, ok, err := svc.AutomaticMatch(ctx, "deepseek-v4.1-flash")
	if err != nil || !ok || match.Model.PromptPricePer1M != 0.3 || match.Model.EndpointProvider != "Together" {
		t.Fatalf("AutomaticMatch = %+v ok=%v err=%v", match, ok, err)
	}
}

func TestSyncDropsStoredResellerRateInFavourOfCatalogPrice(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4-flash")
	// What an earlier sync stored for this model: a reseller endpoint rate that had
	// already overwritten the model-level price in the catalog row.
	store.upstream = []UpstreamModel{{
		ID: "deepseek/deepseek-v4-flash", Author: "deepseek", Name: "DeepSeek V4 Flash 0423",
		PromptPricePer1M: 0.138, CompletionPer1M: 0.275, CacheReadPer1M: 0.028, CacheWritePer1M: 0.138,
		EndpointProvider: "Venice", EndpointTag: "venice",
	}}
	fetcher := &fakeEndpointFetcher{catalog: NewCatalog([]UpstreamModel{{
		ID: "deepseek/deepseek-v4-flash", Author: "deepseek", Name: "DeepSeek V4 Flash 0423",
		PromptPricePer1M: 0.09, CompletionPer1M: 0.18, CacheReadPer1M: 0.018, CacheWritePer1M: 0.09,
	}}, time.Now())}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	// A successful lookup that finds no official host republishes the model's own
	// price instead of carrying the stored reseller rate forward.
	price, found := store.price("deepseek-v4-flash")
	if !found || price.PromptPricePer1M != 0.09 || price.CompletionPer1M != 0.18 || price.CacheReadPer1M != 0.018 || price.EndpointProvider != "" || price.EndpointTag != "" {
		t.Fatalf("stored reseller rate survived the sync: %+v", price)
	}
	if catalog, err := store.ListUpstreamCatalog(ctx); err != nil || len(catalog) != 1 || catalog[0].EndpointProvider != "" || catalog[0].PromptPricePer1M != 0.09 {
		t.Fatalf("stored catalog kept the reseller rate: %+v (%v)", catalog, err)
	}
}

func TestManualLinkLazilyEnrichesEndpointRates(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("custom-alias")
	store.upstream = []UpstreamModel{
		{ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro", PromptPricePer1M: 0.2403, CompletionPer1M: 8.1523, CacheReadPer1M: 0.2, CacheWritePer1M: 0.2403},
	}
	fetcher := &fakeEndpointFetcher{
		updates: map[string]UpstreamModel{
			"moonshotai/kimi-k3.1-pro": {
				ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
				PromptPricePer1M: 2.0, CompletionPer1M: 10.0, CacheReadPer1M: 0.2, CacheWritePer1M: 2.0,
				EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4",
			},
		},
	}
	svc := NewService(store, fetcher, nil)

	preview, err := svc.PreviewModeChange(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1})
	if err != nil || preview.PromptPricePer1M != 2.0 || preview.EndpointProvider != "Moonshot AI" {
		t.Fatalf("PreviewModeChange = %+v (%v)", preview, err)
	}
	// PreviewModeChange must leave the stored catalog unchanged until a write commits.
	if catalog, err := store.ListUpstreamCatalog(ctx); err != nil || len(catalog) != 1 || catalog[0].EndpointProvider != "" || catalog[0].PromptPricePer1M != 0.2403 {
		t.Fatalf("PreviewModeChange mutated backing catalog: %+v (%v)", catalog, err)
	}
	saved, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1})
	if err != nil || saved.PromptPricePer1M != 2.0 || saved.EndpointProvider != "Moonshot AI" || saved.EndpointTag != "moonshotai/mxfp4" {
		t.Fatalf("SetModelMode = %+v (%v)", saved, err)
	}
	// A subsequent mode save reuses the now-committed catalog entry without fetching again.
	if _, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1.5}); err != nil {
		t.Fatal(err)
	}
	if len(fetcher.calls) != 2 {
		t.Fatalf("expected 1 read-only preview + 1 cached save lookup, got %d (%v)", len(fetcher.calls), fetcher.calls)
	}
}

type gatedEndpointFetcher struct {
	catalog       Catalog
	fetchEndpoint func(context.Context, UpstreamModel) (UpstreamModel, bool, error)
}

func (f *gatedEndpointFetcher) Fetch(context.Context) (Catalog, error) {
	return f.catalog, nil
}

func (f *gatedEndpointFetcher) FetchModelEndpoints(ctx context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
	return f.fetchEndpoint(ctx, model)
}

type failingUpdateStore struct {
	*fakeStore
	failUpdate bool
}

func (s *failingUpdateStore) UpdateUpstreamCatalogModel(ctx context.Context, model UpstreamModel) error {
	s.mu.Lock()
	fail := s.failUpdate
	s.mu.Unlock()
	if fail {
		return errors.New("sqlite busy")
	}
	return s.fakeStore.UpdateUpstreamCatalogModel(ctx, model)
}

func TestSyncPreservesCatalogWhenEndpointBudgetExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		store := newFakeStore("fast-model", "slow-model")
		fetcher := &gatedEndpointFetcher{
			catalog: NewCatalog([]UpstreamModel{
				{ID: "vendor/fast-model", Author: "vendor", Name: "Fast", PromptPricePer1M: 0.5, CompletionPer1M: 1.0},
				{ID: "vendor/slow-model", Author: "vendor", Name: "Slow", PromptPricePer1M: 1.5, CompletionPer1M: 3.0},
			}, time.Now()),
			fetchEndpoint: func(epCtx context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
				if model.ID == "vendor/slow-model" {
					<-epCtx.Done()
					return model, false, epCtx.Err()
				}
				model.PromptPricePer1M = 0.8
				model.EndpointProvider = "Vendor"
				return model, true, nil
			},
		}
		svc := NewService(store, fetcher, nil)
		svc.endpointBatchBudget = 40 * time.Millisecond

		if _, err := svc.SyncOnce(ctx); err != nil {
			t.Fatalf("SyncOnce should succeed using catalog rates for timed-out endpoints: %v", err)
		}
		fast, _ := store.price("fast-model")
		slow, _ := store.price("slow-model")
		if fast.PromptPricePer1M != 0.8 || fast.EndpointProvider != "Vendor" {
			t.Fatalf("completed endpoint update was lost: %+v", fast)
		}
		if slow.PromptPricePer1M != 1.5 || slow.EndpointProvider != "" {
			t.Fatalf("timed-out endpoint did not keep catalog rate: %+v", slow)
		}
	})
}

func TestLazyEndpointPersistenceFailureRemainsRetryable(t *testing.T) {
	ctx := context.Background()
	base := newFakeStore("custom-alias")
	base.upstream = []UpstreamModel{
		{ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro", PromptPricePer1M: 0.2403, CompletionPer1M: 8.1523},
	}
	store := &failingUpdateStore{fakeStore: base, failUpdate: true}
	fetcher := &fakeEndpointFetcher{
		updates: map[string]UpstreamModel{
			"moonshotai/kimi-k3.1-pro": {
				ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
				PromptPricePer1M: 2.0, CompletionPer1M: 10.0, EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4",
				Tiers: []PriceTier{{MinPromptTokens: 100_000, PromptPricePer1M: ptr(4.0)}},
			},
		},
	}
	svc := NewService(store, fetcher, nil)

	first, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1})
	if err != nil || first.PromptPricePer1M != 2.0 {
		t.Fatalf("SetModelMode should still save staged rate while keeping catalog update retryable: %+v (%v)", first, err)
	}
	store.mu.Lock()
	store.failUpdate = false
	store.mu.Unlock()
	fetcher.errs = map[string]error{"moonshotai/kimi-k3.1-pro": errors.New("temporary endpoint failure")}

	second, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1.5})
	if err != nil || second.PromptPricePer1M != 2.0 || second.EndpointProvider != "Moonshot AI" || second.EndpointTag != "moonshotai/mxfp4" || second.PriceMultiplier != 1.5 || len(second.Tiers) != 1 || *second.Tiers[0].PromptPricePer1M != 4 {
		t.Fatalf("failed retry must preserve the saved rate and apply the new multiplier: %+v (%v)", second, err)
	}
	if saved, _ := base.price("custom-alias"); saved.PromptPricePer1M != 2.0 || saved.EndpointProvider != "Moonshot AI" || saved.PriceMultiplier != 1.5 {
		t.Fatalf("failed retry overwrote the saved rate: %+v", saved)
	}
	delete(fetcher.errs, "moonshotai/kimi-k3.1-pro")
	third, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1})
	if err != nil || third.PromptPricePer1M != 2.0 || third.EndpointProvider != "Moonshot AI" || len(fetcher.calls) != 3 {
		t.Fatalf("subsequent save did not retry catalog enrichment: %+v calls=%v err=%v", third, fetcher.calls, err)
	}
}

func TestLazyEndpointEmptyResultFallsBackToCatalog(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("custom-alias")
	store.upstream = []UpstreamModel{{ID: "vendor/model", Author: "vendor", PromptPricePer1M: 0.25, CompletionPer1M: 0.5}}
	store.prices = []ModelPrice{{
		Model: "custom-alias", Source: SourceOpenRouter, UpstreamID: "vendor/model",
		PromptPricePer1M: 2, CompletionPer1M: 10, PriceMultiplier: 1, EndpointProvider: "Vendor", EndpointTag: "vendor/std",
	}}
	svc := NewService(store, &fakeEndpointFetcher{}, nil)
	saved, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "vendor/model", Multiplier: 1})
	if err != nil || saved.PromptPricePer1M != 0.25 || saved.EndpointProvider != "" {
		t.Fatalf("successful empty lookup must use catalog rate: %+v (%v)", saved, err)
	}
}

func TestLazyEndpointFailureDoesNotReuseAnotherUpstream(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("custom-alias")
	store.upstream = []UpstreamModel{{ID: "vendor/new", Author: "vendor", PromptPricePer1M: 0.25, CompletionPer1M: 0.5}}
	store.prices = []ModelPrice{{
		Model: "custom-alias", Source: SourceOpenRouter, UpstreamID: "vendor/old",
		PromptPricePer1M: 2, CompletionPer1M: 10, PriceMultiplier: 1, EndpointProvider: "Vendor", EndpointTag: "vendor/std",
	}}
	fetcher := &fakeEndpointFetcher{errs: map[string]error{"vendor/new": errors.New("temporary endpoint failure")}}
	saved, err := NewService(store, fetcher, nil).SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "vendor/new", Multiplier: 1})
	if err != nil || saved.PromptPricePer1M != 0.25 || saved.EndpointProvider != "" || saved.UpstreamID != "vendor/new" {
		t.Fatalf("failed lookup reused a different model's endpoint price: %+v (%v)", saved, err)
	}
}

func TestLazyEndpointDiscardsStaleCatalogGeneration(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("custom-alias")
	store.upstream = []UpstreamModel{
		{ID: "vendor/model-x", Author: "vendor", Name: "Old Snapshot", PromptPricePer1M: 1.0, CompletionPer1M: 2.0},
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	fetcher := &gatedEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "vendor/model-x", Author: "vendor", Name: "Fresh Snapshot", PromptPricePer1M: 9.0, CompletionPer1M: 18.0, EndpointProvider: "Vendor", EndpointTag: "vendor"},
		}, time.Now()),
		fetchEndpoint: func(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
			if model.Name == "Old Snapshot" {
				close(entered)
				<-release
				model.PromptPricePer1M = 3.0
				model.EndpointProvider = "StaleVendor"
				return model, true, nil
			}
			return model, false, nil
		},
	}
	svc := NewService(store, fetcher, nil)

	type previewResult struct {
		price ModelPrice
		err   error
	}
	done := make(chan previewResult, 1)
	go func() {
		saved, err := svc.SetModelMode(ctx, ModeChange{Model: "custom-alias", Mode: ModeLinked, UpstreamID: "vendor/model-x", Multiplier: 1})
		done <- previewResult{price: saved, err: err}
	}()
	select {
	case <-entered:
	case res := <-done:
		t.Fatalf("PreviewModeChange exited before fetching endpoint: %+v", res)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for endpoint fetch")
	}
	// Force a fresh catalog replacement while the old preview fetch is still in flight.
	if _, _, err := svc.currentCatalog(ctx, true, map[string]string{}, map[string]ObservedModel{}); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	res := <-done
	if res.err != nil || res.price.PromptPricePer1M != 9.0 || res.price.EndpointProvider != "Vendor" {
		t.Fatalf("save did not use the replacement catalog: %+v (%v)", res.price, res.err)
	}
	if saved, _ := store.price("custom-alias"); saved.PromptPricePer1M != 9.0 || saved.EndpointProvider != "Vendor" {
		t.Fatalf("stale endpoint result reached the price write: %+v", saved)
	}

	stored, err := svc.StoredCatalog(ctx)
	if err != nil || len(stored) != 1 || stored[0].PromptPricePer1M != 9.0 || stored[0].EndpointProvider != "Vendor" {
		t.Fatalf("stale endpoint result overwrote newer catalog snapshot: %+v (%v)", stored, err)
	}
}

func TestSyncPreservesVerifiedEndpointRateOnTransientError(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("kimi-k3.1-pro")
	store.prices = []ModelPrice{{
		Model: "kimi-k3.1-pro", PromptPricePer1M: 2.0, CompletionPer1M: 10.0,
		PriceMultiplier: 1, Source: SourceOpenRouter, UpstreamID: "moonshotai/kimi-k3.1-pro",
		EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4", MatchKind: MatchExact,
	}}
	store.upstream = []UpstreamModel{{
		ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
		PromptPricePer1M: 2.0, CompletionPer1M: 10.0,
		EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4",
	}}
	fetcher := &fakeEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{{
			ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
			PromptPricePer1M: 0.2403, CompletionPer1M: 8.1523,
		}}, time.Now()),
		errs: map[string]error{"moonshotai/kimi-k3.1-pro": errors.New("upstream 503")},
	}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := store.price("kimi-k3.1-pro")
	if got.PromptPricePer1M != 2.0 || got.CompletionPer1M != 10.0 || got.EndpointProvider != "Moonshot AI" {
		t.Fatalf("transient endpoint error reverted verified price: %+v", got)
	}
}

func TestCheckedSaveDoesNotPublishStagedEndpointOnRevisionConflict(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("custom-alias")
	store.upstream = []UpstreamModel{{
		ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
		PromptPricePer1M: 0.2403, CompletionPer1M: 8.1523,
	}}
	fetcher := &fakeEndpointFetcher{
		updates: map[string]UpstreamModel{
			"moonshotai/kimi-k3.1-pro": {
				ID: "moonshotai/kimi-k3.1-pro", Author: "moonshotai", Name: "Kimi K3.1 Pro",
				PromptPricePer1M: 2.0, CompletionPer1M: 10.0, EndpointProvider: "Moonshot AI", EndpointTag: "moonshotai/mxfp4",
			},
		},
	}
	svc := NewService(store, fetcher, nil)
	conflictErr := errors.New("revision conflict")
	if _, err := svc.SetModelModeChecked(ctx, ModeChange{
		Model: "custom-alias", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1,
	}, func([]ModelPrice) error {
		return conflictErr
	}); !errors.Is(err, conflictErr) {
		t.Fatalf("expected conflict error, got %v", err)
	}
	// A refused save for an unknown model must also leave StoredCatalog unmodified.
	if _, err := svc.SetModelMode(ctx, ModeChange{
		Model: "not-configured-model", Mode: ModeLinked, UpstreamID: "moonshotai/kimi-k3.1-pro", Multiplier: 1,
	}); !errors.Is(err, ErrModelNotInCatalog) {
		t.Fatalf("expected ErrModelNotInCatalog, got %v", err)
	}
	catalog, err := svc.StoredCatalog(ctx)
	if err != nil || len(catalog) != 1 || catalog[0].EndpointProvider != "" || catalog[0].PromptPricePer1M != 0.2403 {
		t.Fatalf("rejected save leaked staged endpoint update into catalog: %+v (%v)", catalog, err)
	}
}

func TestSyncKeepsVerifiedPinWhenEmptyLookupOverlapsSave(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("alias-model")
	store.models["alias-model"] = "vendor/model-x"
	base := UpstreamModel{ID: "vendor/model-x", Author: "vendor", Name: "Model X", PromptPricePer1M: 0.2, CompletionPer1M: 0.4}
	store.upstream = []UpstreamModel{base}
	entered := make(chan struct{})
	release := make(chan struct{})
	var calls int
	var mu sync.Mutex
	fetcher := &gatedEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{base}, time.Now()),
		fetchEndpoint: func(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
			mu.Lock()
			calls++
			call := calls
			mu.Unlock()
			if call == 1 {
				close(entered)
				<-release
				return model, false, nil
			}
			if call > 2 {
				return model, false, nil
			}
			model.PromptPricePer1M = 2
			model.CompletionPer1M = 10
			model.EndpointProvider = "Vendor"
			model.EndpointTag = "vendor/std"
			return model, true, nil
		},
	}
	svc := NewService(store, fetcher, nil)
	done := make(chan error, 1)
	go func() { _, err := svc.SyncOnce(ctx); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("sync exited before lookup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sync endpoint lookup")
	}
	if _, err := svc.SetModelMode(ctx, ModeChange{Model: "alias-model", Mode: ModeLinked, UpstreamID: base.ID, Multiplier: 1}); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, _ := store.price("alias-model"); got.PromptPricePer1M != 2 || got.EndpointProvider != "Vendor" {
		t.Fatalf("sync discarded the newer verified pin: %+v", got)
	}
	if catalog, err := store.ListUpstreamCatalog(ctx); err != nil || len(catalog) != 1 || catalog[0].PromptPricePer1M != 2 || catalog[0].EndpointProvider != "Vendor" {
		t.Fatalf("sync discarded the verified catalog rate: %+v (%v)", catalog, err)
	}
	// A later successful empty lookup, without another concurrent save, is
	// authoritative and restores the catalog price.
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := store.price("alias-model"); got.PromptPricePer1M != 0.2 || got.EndpointProvider != "" {
		t.Fatalf("later empty lookup should restore the catalog rate: %+v", got)
	}
}

func TestSyncDoesNotReplayRateAfterNewerEmptySave(t *testing.T) {
	ctx := context.Background()
	base := newFakeStore("alias-model")
	base.models["alias-model"] = "vendor/a"
	base.links["alias-model"] = "vendor/b"
	base.upstream = []UpstreamModel{
		{ID: "vendor/a", Author: "vendor", PromptPricePer1M: 1, CompletionPer1M: 2},
		{ID: "vendor/b", Author: "vendor", PromptPricePer1M: 0.2, CompletionPer1M: 0.4},
	}
	store := &failingUpdateStore{fakeStore: base, failUpdate: true}
	entered, release := make(chan struct{}), make(chan struct{})
	syncBReady := make(chan struct{})
	var mu sync.Mutex
	var bCalls int
	fetcher := &gatedEndpointFetcher{
		catalog: NewCatalog(append([]UpstreamModel(nil), base.upstream...), time.Now()),
		fetchEndpoint: func(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
			if model.ID == "vendor/a" {
				close(entered)
				<-release
				return model, false, nil
			}
			mu.Lock()
			bCalls++
			call := bCalls
			mu.Unlock()
			if call == 1 {
				model.PromptPricePer1M, model.CompletionPer1M = 3, 15
				model.EndpointProvider, model.EndpointTag = "Sync Vendor", "sync/std"
				close(syncBReady)
				return model, true, nil
			}
			if call == 2 {
				model.PromptPricePer1M, model.CompletionPer1M = 2, 10
				model.EndpointProvider, model.EndpointTag = "Vendor B", "vendor-b/std"
				return model, true, nil
			}
			return model, false, nil
		},
	}
	svc := NewService(store, fetcher, nil)
	done := make(chan error, 1)
	go func() { _, err := svc.SyncOnce(ctx); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("sync exited before lookup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sync endpoint lookup")
	}
	select {
	case <-syncBReady:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("timed out waiting for the sync's earlier verified endpoint")
	}
	change := ModeChange{Model: "alias-model", Mode: ModeLinked, UpstreamID: "vendor/b", Multiplier: 1}
	first, err := svc.SetModelMode(ctx, change)
	if err != nil || first.PromptPricePer1M != 2 {
		close(release)
		t.Fatalf("first save did not verify endpoint: %+v (%v)", first, err)
	}
	second, err := svc.SetModelMode(ctx, change)
	close(release)
	if err != nil || second.PromptPricePer1M != 0.2 || second.EndpointProvider != "" {
		t.Fatalf("second save did not adopt successful empty result: %+v (%v)", second, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, _ := base.price("alias-model"); got.PromptPricePer1M != 0.2 || got.EndpointProvider != "" {
		t.Fatalf("sync replayed a verified price invalidated by the newer save: %+v", got)
	}
}

func TestSyncKeepsCachedVerifiedPinSavedDuringDownload(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("alias-model")
	store.models["alias-model"] = "vendor/model-x"
	base := UpstreamModel{ID: "vendor/model-x", Author: "vendor", PromptPricePer1M: 0.2, CompletionPer1M: 0.4}
	verified := base
	verified.PromptPricePer1M, verified.CompletionPer1M = 2, 10
	verified.EndpointProvider, verified.EndpointTag = "Vendor", "vendor/std"
	store.upstream = []UpstreamModel{verified}
	entered, release := make(chan struct{}), make(chan struct{})
	fetcher := &gatedEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{base}, time.Now()),
		fetchEndpoint: func(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
			close(entered)
			<-release
			return model, false, nil
		},
	}
	svc := NewService(store, fetcher, nil)
	done := make(chan error, 1)
	go func() { _, err := svc.SyncOnce(ctx); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("sync exited before lookup: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sync endpoint lookup")
	}
	_, err := svc.SetModelMode(ctx, ModeChange{Model: "alias-model", Mode: ModeLinked, UpstreamID: base.ID, Multiplier: 1})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, _ := store.price("alias-model"); got.PromptPricePer1M != 2 || got.EndpointProvider != "Vendor" {
		t.Fatalf("sync discarded the cached verified pin: %+v", got)
	}
}

func TestSyncPreservesEndpointRateForPinSavedDuringDownload(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("alias-model")
	store.upstream = []UpstreamModel{
		{ID: "vendor/a", Author: "vendor", Name: "A", PromptPricePer1M: 1.0, CompletionPer1M: 2.0},
		{ID: "vendor/b", Author: "vendor", Name: "B", PromptPricePer1M: 0.2, CompletionPer1M: 0.4},
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	fetcher := &gatedEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "vendor/a", Author: "vendor", Name: "A", PromptPricePer1M: 1.0, CompletionPer1M: 2.0},
			{ID: "vendor/b", Author: "vendor", Name: "B", PromptPricePer1M: 0.2, CompletionPer1M: 0.4},
		}, time.Now()),
		fetchEndpoint: func(_ context.Context, model UpstreamModel) (UpstreamModel, bool, error) {
			if model.ID == "vendor/a" {
				close(entered)
				<-release
				return model, false, nil
			}
			if model.ID == "vendor/b" {
				model.PromptPricePer1M = 2.0
				model.CompletionPer1M = 10.0
				model.EndpointProvider = "Vendor B"
				model.EndpointTag = "vendor-b/std"
				return model, true, nil
			}
			return model, false, nil
		},
	}
	svc := NewService(store, fetcher, nil)
	store.models["alias-model"] = "vendor/a"

	syncDone := make(chan error, 1)
	go func() {
		_, err := svc.SyncOnce(ctx)
		syncDone <- err
	}()
	select {
	case <-entered:
	case err := <-syncDone:
		t.Fatalf("SyncOnce returned before endpoint fetch started: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for sync endpoint fetch")
	}

	// While SyncOnce is fetching vendor/a, operator pins alias-model -> vendor/b.
	if _, err := svc.SetModelMode(ctx, ModeChange{
		Model: "alias-model", Mode: ModeLinked, UpstreamID: "vendor/b", Multiplier: 1,
	}); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := <-syncDone; err != nil {
		t.Fatal(err)
	}

	got, _ := store.price("alias-model")
	if got.UpstreamID != "vendor/b" || got.PromptPricePer1M != 2.0 || got.EndpointProvider != "Vendor B" {
		t.Fatalf("sync overwrote concurrent pin's verified endpoint rate: %+v", got)
	}
}

func TestUnverifiedPinsNamesLinksNoNameConfirms(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4.1-flash", "deepseek-v4-flash", "kimi-k3.1-pro-high")
	store.upstream = loadFixtureCatalog(t).Models
	svc := NewService(store, &fakeFetcher{}, nil)
	store.models["gateway-favorite"] = "gateway-favorite"
	rows := []ModelPrice{
		// Pinned to a lookalike: no OpenRouter model answers to this name, and the
		// pin is close enough to be what a similarity rank would have offered.
		{Model: "deepseek-v4.1-flash", Mode: ModeLinked, UpstreamID: "deepseek/deepseek-v4-flash", Source: SourceOpenRouter},
		// Pinned to a model the name does match, so the link is not in question.
		{Model: "deepseek-v4-flash", Mode: ModeLinked, UpstreamID: "deepseek/deepseek-v4-flash", Source: SourceOpenRouter},
		// An operator's own alias names nothing in common with the pin.
		{Model: "gateway-favorite", Mode: ModeLinked, UpstreamID: "deepseek/deepseek-v4-flash", Source: SourceOpenRouter},
		{Model: "kimi-k3.1-pro-high", Mode: ModeCustom, Source: SourceManual},
	}
	pins, err := svc.UnverifiedPins(ctx, rows)
	if err != nil {
		t.Fatal(err)
	}
	if !pins["deepseek-v4.1-flash"] || pins["gateway-favorite"] || pins["deepseek-v4-flash"] || pins["kimi-k3.1-pro-high"] {
		t.Fatalf("unverified pins = %v", pins)
	}
}

// A model OpenRouter only lists through resellers is priced by the maker's own
// published rate, stored beside the OpenRouter catalog and replaced whole.
func TestSyncCorroboratesResellerFloorWithMakerListPrice(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4-flash", "glm-5.2", "gpt-5.4")
	list, err := DecodeListPrices([]byte(`{
		"deepseek": {"models": {"deepseek-v4-flash": {"id":"deepseek-v4-flash","cost":{"input":0.15,"output":0.6,"cache_read":0.003}}}},
		"openai": {"models": {"gpt-5.4": {"id":"gpt-5.4","cost":{"input":9,"output":15}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", Name: "DeepSeek V4 Flash", PromptPricePer1M: 0.09, CompletionPer1M: 0.18},
			// A maker endpoint answers for this one, so its list price is irrelevant.
			{ID: "z-ai/glm-5.2", Author: "z-ai", Name: "GLM 5.2", PromptPricePer1M: 0.007, CompletionPer1M: 5.8},
			// A windowed rate must keep its tiers.
			{ID: "openai/gpt-5.4", Author: "openai", Name: "GPT-5.4", PromptPricePer1M: 2.5, CompletionPer1M: 15,
				Tiers: []PriceTier{{UTCStart: ptr(100), UTCEnd: ptr(400), PromptPricePer1M: ptr(float64(5))}}},
		}, time.Now()),
		updates: map[string]UpstreamModel{
			"z-ai/glm-5.2": {
				ID: "z-ai/glm-5.2", Author: "z-ai", Name: "GLM 5.2",
				PromptPricePer1M: 1.4, CompletionPer1M: 4.4, EndpointProvider: "Z.AI", EndpointTag: "z-ai/fp8",
			},
		},
		listPrices: &list,
	}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}

	deepseek, _ := store.price("deepseek-v4-flash")
	if deepseek.PromptPricePer1M != 0.15 || deepseek.CompletionPer1M != 0.6 || deepseek.CacheReadPer1M != 0.003 {
		t.Fatalf("reseller floor not raised to the maker list price: %+v", deepseek)
	}
	if deepseek.EndpointProvider != "deepseek" || deepseek.EndpointTag != ListPriceTag {
		t.Fatalf("list price provenance = %q/%q", deepseek.EndpointProvider, deepseek.EndpointTag)
	}

	glm, _ := store.price("glm-5.2")
	if glm.PromptPricePer1M != 1.4 || glm.EndpointProvider != "Z.AI" {
		t.Fatalf("an official endpoint must not be replaced by a list price: %+v", glm)
	}

	gpt, _ := store.price("gpt-5.4")
	if gpt.PromptPricePer1M != 2.5 || len(gpt.Tiers) != 1 || gpt.Tiers[0].PromptPricePer1M == nil || *gpt.Tiers[0].PromptPricePer1M != 5 {
		t.Fatalf("a windowed rate must keep its tiers: %+v", gpt)
	}
	if fetcher.listCalls != 1 {
		t.Fatalf("one download must serve every model, got %d", fetcher.listCalls)
	}

	// Nothing of the maker's file is stored: the price book keeps the rate it chose.
	// A later outage reuses the copy still in memory rather than the reseller floor.
	fetcher.listErr = errors.New("models.dev unreachable")
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	kept, _ := store.price("deepseek-v4-flash")
	if kept.PromptPricePer1M != 0.15 || kept.EndpointTag != ListPriceTag {
		t.Fatalf("a failed list download must keep the chosen rate: %+v", kept)
	}

	// A restarted process has no copy at all. The sync then leaves the verified list
	// price alone instead of rewriting the row from the reseller floor.
	restarted := NewService(store, fetcher, nil)
	if _, err := restarted.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	kept, _ = store.price("deepseek-v4-flash")
	if kept.PromptPricePer1M != 0.15 || kept.EndpointTag != ListPriceTag || kept.EndpointProvider != "deepseek" {
		t.Fatalf("an unreachable list catalog must not undo a verified list price: %+v", kept)
	}
}

func TestListPriceDownloadIsSkippedWhenNoModelNeedsIt(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("glm-5.2")
	list, err := DecodeListPrices([]byte(`{"zai":{"models":{"glm-5.2":{"id":"glm-5.2","cost":{"input":1.4,"output":4.4}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "z-ai/glm-5.2", Author: "z-ai", Name: "GLM 5.2", PromptPricePer1M: 1.4, CompletionPer1M: 4.4},
		}, time.Now()),
		updates: map[string]UpstreamModel{
			"z-ai/glm-5.2": {ID: "z-ai/glm-5.2", Author: "z-ai", PromptPricePer1M: 1.4, CompletionPer1M: 4.4, EndpointProvider: "Z.AI", EndpointTag: "z-ai/fp8"},
		},
		listPrices: &list,
	}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if fetcher.listCalls != 0 {
		t.Fatalf("a table of official endpoints must not download the list catalog, got %d", fetcher.listCalls)
	}
}

// The maker list is stored the way the OpenRouter catalog is: a restart reads it
// back from SQLite, so an offline start still corroborates a reseller floor
// without touching the network.
func TestListPriceSnapshotSurvivesRestartWithoutNetwork(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4-flash")
	created := time.Now()
	stored, err := DecodeListPrices([]byte(`{"deepseek":{"models":{"deepseek-v4-flash":{"id":"deepseek-v4-flash","cost":{"input":0.15,"output":0.6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceListPriceCatalog(ctx, stored.records(), created.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	catalog := NewCatalog([]UpstreamModel{
		{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", Name: "DeepSeek V4 Flash", PromptPricePer1M: 0.09, CompletionPer1M: 0.18},
	}, created)
	// A fresh process whose downloader is broken: only the stored snapshot can answer.
	offline := &fakeEndpointFetcher{catalog: catalog, listErr: errors.New("no network")}
	svc := NewService(store, offline, nil)
	prices := svc.listPrices(ctx)
	if !prices.available {
		t.Fatal("a stored list-price snapshot must answer without the network")
	}
	if price, corroborated := prices.catalog.Corroborate(catalog.Models[0]); !corroborated || price.Prompt != 0.15 || price.Completion != 0.6 {
		t.Fatalf("stored snapshot corroboration = %+v ok=%v", price, corroborated)
	}
}

func TestListPriceSnapshotIsReplacedWholeAndBoundedInSize(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	first, err := DecodeListPrices([]byte(`{"acme":{"models":{"a":{"id":"a","cost":{"input":1,"output":2}},"b":{"id":"b","cost":{"input":3,"output":4}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceListPriceCatalog(ctx, first.records(), 1); err != nil {
		t.Fatal(err)
	}
	second, err := DecodeListPrices([]byte(`{"acme":{"models":{"a":{"id":"a","cost":{"input":5,"output":6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceListPriceCatalog(ctx, second.records(), 3); err != nil {
		t.Fatal(err)
	}
	records, fetchedAt, err := store.ListListPriceCatalog(ctx)
	if err != nil || fetchedAt != 3 || len(records) != 1 || records[0].Prompt != 5 {
		t.Fatalf("replaced snapshot = %+v at %d (%v)", records, fetchedAt, err)
	}
}

// A maker endpoint is the authority. The list catalog is only consulted for
// models that have none, so a model whose maker also publishes a China-platform
// price never trades a correct endpoint rate for a regional list.
func TestMakerEndpointOutranksListPrice(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("step-5")
	list, err := DecodeListPrices([]byte(`{
		"stepfun":    {"models": {"step-5": {"id":"step-5","cost":{"input":1.05043,"output":3.00124}}}},
		"stepfun-ai": {"models": {"step-5": {"id":"step-5","cost":{"input":1,"output":2.7}}}}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "stepfun/step-5", Author: "stepfun", Name: "StepFun: Step 5", OutputModalities: []string{"text"}, PromptPricePer1M: 1, CompletionPer1M: 2.7},
		}, time.Now()),
		updates: map[string]UpstreamModel{
			"stepfun/step-5": {
				ID: "stepfun/step-5", Author: "stepfun", Name: "StepFun: Step 5", OutputModalities: []string{"text"},
				PromptPricePer1M: 1, CompletionPer1M: 2.7, EndpointProvider: "StepFun", EndpointTag: "stepfun/fp8",
			},
		},
		listPrices: &list,
	}
	svc := NewService(store, fetcher, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	price, found := store.price("step-5")
	if !found {
		t.Fatal("step-5 was not priced")
	}
	if price.PromptPricePer1M != 1 || price.CompletionPer1M != 2.7 {
		t.Fatalf("the maker endpoint must win over a regional list price: %+v", price)
	}
	if price.EndpointProvider != "StepFun" || price.EndpointTag != "stepfun/fp8" {
		t.Fatalf("provenance = %q/%q, want the maker endpoint", price.EndpointProvider, price.EndpointTag)
	}
	if fetcher.listCalls != 0 {
		t.Fatalf("a table of maker endpoints must not download the list catalog, got %d", fetcher.listCalls)
	}
}

// A preview must not write. Showing a proposal for a model whose maker catalog has
// expired reads the snapshot in hand and never replaces the stored one.
func TestPreviewDoesNotDownloadListPrices(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4-flash")
	list, err := DecodeListPrices([]byte(`{"deepseek":{"models":{"deepseek-v4-flash":{"id":"deepseek-v4-flash","cost":{"input":0.15,"output":0.6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	// A stored snapshot older than the cache TTL, so only a download could refresh it.
	if err := store.ReplaceListPriceCatalog(ctx, list.records(), time.Now().Add(-2*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	fetcher := &fakeEndpointFetcher{
		catalog: NewCatalog([]UpstreamModel{
			{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", Name: "DeepSeek V4 Flash", PromptPricePer1M: 0.09, CompletionPer1M: 0.18},
		}, time.Now()),
		listPrices: &list,
	}
	store.upstream = fetcher.catalog.Models
	svc := NewService(store, fetcher, nil)
	if _, err := svc.PreviewModeChange(ctx, ModeChange{Model: "deepseek-v4-flash", Mode: ModeLinked, UpstreamID: "deepseek/deepseek-v4-flash", Multiplier: 1}); err != nil {
		t.Fatal(err)
	}
	if fetcher.listCalls != 0 {
		t.Fatalf("a preview must not download maker list prices, got %d", fetcher.listCalls)
	}
	// The stored fetch time is untouched, so nothing was published either.
	if _, fetchedAt, err := store.ListListPriceCatalog(ctx); err != nil || fetchedAt == 0 {
		t.Fatalf("stored snapshot disturbed: %d (%v)", fetchedAt, err)
	}
}

// An empty download is a failed read: it must not replace a usable snapshot, and the
// next attempt waits instead of retrying on every eligible call.
func TestEmptyListPriceDownloadKeepsSnapshotAndBacksOff(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("deepseek-v4-flash")
	good, err := DecodeListPrices([]byte(`{"deepseek":{"models":{"deepseek-v4-flash":{"id":"deepseek-v4-flash","cost":{"input":0.15,"output":0.6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceListPriceCatalog(ctx, good.records(), time.Now().Add(-2*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	empty := ListPriceCatalog{}
	fetcher := &fakeEndpointFetcher{listPrices: &empty}
	svc := NewService(store, fetcher, nil)

	first := svc.listPrices(ctx)
	if !first.available {
		t.Fatal("the stored snapshot must still answer after an empty download")
	}
	if price, corroborated := first.catalog.Corroborate(UpstreamModel{ID: "deepseek/deepseek-v4-flash", Author: "deepseek", OutputModalities: []string{"text"}, PromptPricePer1M: 0.09, CompletionPer1M: 0.18}); !corroborated || price.Prompt != 0.15 {
		t.Fatalf("usable snapshot lost: %+v ok=%v", price, corroborated)
	}
	if fetcher.listCalls != 1 {
		t.Fatalf("one download expected, got %d", fetcher.listCalls)
	}
	// The retry interval holds, so a burst of saves does not each wait out a timeout.
	if !svc.listPrices(ctx).available {
		t.Fatal("fallback must still answer while the retry waits")
	}
	if fetcher.listCalls != 1 {
		t.Fatalf("a failed download must back off, got %d downloads", fetcher.listCalls)
	}
}

// After a restart the sync may find no maker endpoint and then fail to read the list
// prices. The saved list rate survives that sync, so a later save that only changes
// the multiplier must keep it too: the catalog still holds the reseller floor.
func TestSaveAfterUnreachableListPricesKeepsSavedRate(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("alias-model")
	store.models["alias-model"] = "vendor/x"
	store.upstream = []UpstreamModel{
		{ID: "vendor/x", Author: "vendor", PromptPricePer1M: 0.09, CompletionPer1M: 0.18},
	}
	store.prices = []ModelPrice{{
		Model: "alias-model", Source: SourceOpenRouter, UpstreamID: "vendor/x", Mode: ModeLinked,
		PromptPricePer1M: 0.15, CompletionPer1M: 0.6, EndpointProvider: "Vendor", EndpointTag: ListPriceTag,
		PriceMultiplier: 1,
	}}
	// The listing that produced the saved rate is gone, and so is the network.
	offline := &fakeEndpointFetcher{catalog: NewCatalog(append([]UpstreamModel(nil), store.upstream...), time.Now()), listErr: errors.New("no network")}
	svc := NewService(store, offline, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if kept, _ := store.price("alias-model"); kept.PromptPricePer1M != 0.15 || kept.CompletionPer1M != 0.6 {
		t.Fatalf("sync dropped the saved list rate: %+v", kept)
	}
	// A multiplier edit must not fall back to the catalog floor either.
	saved, err := svc.SetModelMode(ctx, ModeChange{Model: "alias-model", Mode: ModeLinked, UpstreamID: "vendor/x", Multiplier: 2})
	if err != nil {
		t.Fatal(err)
	}
	if saved.PromptPricePer1M != 0.15 || saved.CompletionPer1M != 0.6 || saved.EndpointTag != ListPriceTag || saved.PriceMultiplier != 2 {
		t.Fatalf("multiplier save lost the maker list rate: %+v", saved)
	}
}

// A download whose store write failed keeps its rate in memory and on the price row.
// After a restart that must not be replaced by the older stored snapshot, because a
// list price may raise a catalog rate but never lower it.
func TestStaleListSnapshotDoesNotLowerSavedRate(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore("alias-model")
	store.models["alias-model"] = "vendor/x"
	store.upstream = []UpstreamModel{
		{ID: "vendor/x", Author: "vendor", PromptPricePer1M: 0.09, CompletionPer1M: 0.18},
	}
	store.prices = []ModelPrice{{
		Model: "alias-model", Source: SourceOpenRouter, UpstreamID: "vendor/x", Mode: ModeLinked,
		PromptPricePer1M: 0.2, CompletionPer1M: 0.8, EndpointProvider: "Vendor", EndpointTag: ListPriceTag,
		PriceMultiplier: 1,
	}}
	older, err := DecodeListPrices([]byte(`{"vendor":{"models":{"x":{"id":"vendor/x","cost":{"input":0.15,"output":0.6}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceListPriceCatalog(ctx, older.records(), time.Now().Add(-2*time.Hour).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	// The newer download is unreachable, so only the older stored snapshot can answer.
	offline := &fakeEndpointFetcher{catalog: NewCatalog(append([]UpstreamModel(nil), store.upstream...), time.Now()), listErr: errors.New("no network")}
	svc := NewService(store, offline, nil)
	if _, err := svc.SyncOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if kept, _ := store.price("alias-model"); kept.PromptPricePer1M != 0.2 || kept.CompletionPer1M != 0.8 {
		t.Fatalf("an older snapshot lowered a saved list rate: %+v", kept)
	}
}

func TestNotifyModelsChangedDebouncesAndHonorsCooldown(t *testing.T) {
	store := newFakeStore("claude-opus-5.5")
	store.upstream = loadFixtureCatalog(t).Models
	var listCalls atomic.Int64
	lister := &countingModelLister{calls: &listCalls, models: []string{"claude-opus-5.5"}}
	svc := NewService(store, &fakeFetcher{catalog: loadFixtureCatalog(t)}, nil)
	svc.SetModelLister(lister)
	svc.SetNotifyPolicy(40*time.Millisecond, 250*time.Millisecond)

	// Burst #1 coalesces into 1 catalog refresh after the trailing debounce.
	for range 10 {
		svc.NotifyModelsChanged()
	}
	deadline := time.Now().Add(2 * time.Second)
	for listCalls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if listCalls.Load() != 1 {
		t.Fatalf("burst #1 calls = %d, want 1", listCalls.Load())
	}
	// Wait for worker to record lastCatalogSyncAt and exit.
	for svc.IsRunning() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// Burst #2 immediately inside the 250ms cooldown must NOT fire immediately
	// and must not report IsRunning() while waiting out cooldown.
	for range 10 {
		svc.NotifyModelsChanged()
	}
	time.Sleep(80 * time.Millisecond)
	if listCalls.Load() != 1 {
		t.Fatalf("burst #2 bypassed cooldown: calls = %d, want 1", listCalls.Load())
	}
	if svc.IsRunning() {
		t.Fatal("IsRunning() must be false while waiting out background cooldown")
	}
	// Once cooldown elapses, the coalesced burst runs exactly once.
	deadline = time.Now().Add(2 * time.Second)
	for listCalls.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if listCalls.Load() != 2 {
		t.Fatalf("coalesced burst #2 did not execute after cooldown: calls = %d", listCalls.Load())
	}
	for svc.IsRunning() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// Explicit TriggerSync during an active cooldown wakes immediately and bypasses cooldown.
	svc.SetNotifyPolicy(40*time.Millisecond, 10*time.Second)
	svc.NotifyModelsChanged()
	time.Sleep(30 * time.Millisecond)
	if svc.IsRunning() {
		t.Fatal("expected cooldown wait before TriggerSync")
	}
	startedAt := time.Now()
	if !svc.TriggerSync() {
		t.Fatal("explicit TriggerSync during cooldown must be accepted")
	}
	deadline = time.Now().Add(2 * time.Second)
	for listCalls.Load() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if listCalls.Load() != 3 || time.Since(startedAt) > 2*time.Second {
		t.Fatalf("TriggerSync did not bypass 10s cooldown: calls=%d elapsed=%v", listCalls.Load(), time.Since(startedAt))
	}
}

type countingModelLister struct {
	calls  *atomic.Int64
	models []string
}

func (l *countingModelLister) ListConfiguredModels(context.Context) ([]string, error) {
	l.calls.Add(1)
	return l.models, nil
}
