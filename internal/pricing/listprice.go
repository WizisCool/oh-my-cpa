package pricing

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strings"
	"time"

	"github.com/oh-my-cpa/oh-my-cpa/internal/remotedata"
)

// ListPriceURL is the public list-price catalog of model makers. Like the
// OpenRouter catalog it is downloaded at run time and stored in SQLite, never
// bundled with the binary or committed to the repository: there is nothing here
// for a maintainer to refresh, and a restart still has a verified snapshot.
const ListPriceURL = "https://models.dev/api.json"

const (
	listPriceMaxBytes = 32 << 20
	listPriceTimeout  = 20 * time.Second
	// ListPriceTag marks a rate that came from a maker's published list price
	// rather than from an endpoint OpenRouter serves.
	ListPriceTag = "list"
)

// perMillionUSD reads a models.dev rate, which is already USD per 1M tokens.
// OpenRouter quotes per-token decimals scaled by perMillion; this catalog quotes
// the per-million figure directly, so the two must not share a reader.
func perMillionUSD(raw json.RawMessage) (float64, bool) {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if text == "" || text == "null" {
		return 0, false
	}
	value, ok := new(big.Rat).SetString(text)
	if !ok || value.Sign() < 0 {
		return 0, false
	}
	scaled, _ := value.Float64()
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) {
		return 0, false
	}
	return scaled, true
}

// ListPrice is one maker's published rate for one model.
type ListPrice struct {
	Provider string
	// Region is the platform this listing applies to, so a price read from it can be
	// explained as a regional list rather than a different maker.
	Region     string
	Prompt     float64
	Completion float64
	CacheRead  float64
	CacheWrite float64
}

// ListPriceRecord is one provider entry as the catalog stores it: the maker's
// own listing of one model, reduced to the identity and the four rates. It is
// the same shape whether it just arrived from the network or was read back from
// SQLite, so one builder serves both.
type ListPriceRecord struct {
	Provider string
	// Region is where this listing applies: a maker that sells through separate
	// regional platforms publishes one price list per region, and OpenRouter routes
	// through the global one. Empty means the listing carries no regional split.
	Region           string
	ModelID          string
	CanonicalModelID string
	Prompt           float64
	Completion       float64
	CacheRead        float64
	CacheWrite       float64
}

// listPriceRecord is one indexed entry: the stored record plus the identity
// parts a lookup compares.
type listPriceRecord struct {
	record  ListPriceRecord
	version string
}

// ListPriceCatalog indexes a snapshot by provider and by normalized name. It is
// built from a download or from the stored rows, so a lookup is a map read either
// way.
type ListPriceCatalog struct {
	byName map[string]map[string]listPriceRecord
	rows   []ListPriceRecord
}

// records returns the rows this catalog was built from, ready to store.
func (c ListPriceCatalog) records() []ListPriceRecord { return c.rows }

type listPriceEnvelope map[string]struct {
	Name   string `json:"name"`
	Models map[string]struct {
		ID               string                     `json:"id"`
		CanonicalModelID string                     `json:"canonical_model_id"`
		Cost             map[string]json.RawMessage `json:"cost"`
	} `json:"models"`
}

// NewListPriceCatalog indexes records that came from a download or from SQLite.
//
// A record is dropped when its own name and its canonical identity disagree about
// the version: models.dev lists the maker's `deepseek-v4-flash` alias against the
// canonical `deepseek/deepseek-v4.1-flash-1017`, so indexing it would let a v4.1
// rate answer for v4. The canonical is read only as that guard, never as a lookup
// key — a second index of one snapshot's aliases would have to survive a SQLite
// round trip identically, and a lookup by name does not need it.
func NewListPriceCatalog(records []ListPriceRecord) ListPriceCatalog {
	catalog := ListPriceCatalog{
		byName: make(map[string]map[string]listPriceRecord, 64),
		rows:   records,
	}
	for _, record := range records {
		provider := strings.ToLower(strings.TrimSpace(record.Provider))
		if provider == "" || record.ModelID == "" || record.Prompt <= 0 || record.Completion <= 0 {
			continue
		}
		version := modelVersion(record.ModelID)
		if canonical := strings.TrimSpace(record.CanonicalModelID); canonical != "" {
			// Silence is not agreement: an alias whose own name carries no version cannot
			// show that it belongs to the release its canonical identity names, and
			// models.dev lists `deepseek-chat` against `deepseek-v4-flash` and
			// `gpt-chat-latest` against `gpt-5.5-instant` exactly that way. Keeping it
			// would let one release's rate answer for another's.
			if canonicalVersion := modelVersion(canonical); canonicalVersion != "" && canonicalVersion != version {
				continue
			}
		}
		if catalog.byName[provider] == nil {
			catalog.byName[provider] = make(map[string]listPriceRecord, 8)
		}
		name := NormalizeModelKey(upstreamSlug(record.ModelID))
		if _, exists := catalog.byName[provider][name]; !exists {
			catalog.byName[provider][name] = listPriceRecord{record: record, version: version}
		}
	}
	return catalog
}

// DecodeListPrices reads models.dev's catalog. Every provider entry with a
// usable input and output rate becomes one record.
func DecodeListPrices(body []byte) (ListPriceCatalog, error) {
	var envelope listPriceEnvelope
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	if err := decoder.Decode(&envelope); err != nil {
		return ListPriceCatalog{}, fmt.Errorf("decode list prices: %w", err)
	}
	records := make([]ListPriceRecord, 0, len(envelope)*8)
	for provider, entry := range envelope {
		provider = strings.ToLower(strings.TrimSpace(provider))
		if provider == "" {
			continue
		}
		region := listPriceRegion(provider, entry.Name)
		for modelID, model := range entry.Models {
			prompt, promptOK := perMillionUSD(model.Cost["input"])
			completion, completionOK := perMillionUSD(model.Cost["output"])
			if !promptOK || !completionOK || prompt <= 0 || completion <= 0 || math.IsInf(prompt, 0) || math.IsInf(completion, 0) {
				continue
			}
			cacheRead, hasCacheRead := perMillionUSD(model.Cost["cache_read"])
			cacheWrite, hasCacheWrite := perMillionUSD(model.Cost["cache_write"])
			if !hasCacheRead {
				cacheRead = prompt
			}
			if !hasCacheWrite {
				cacheWrite = prompt
			}
			id := strings.TrimSpace(model.ID)
			if id == "" {
				id = strings.TrimSpace(modelID)
			}
			if id == "" {
				// A record with no identity is not part of a usable download, and counting
				// it would let an otherwise empty payload pass as one.
				continue
			}
			records = append(records, ListPriceRecord{
				Provider: provider, Region: region, ModelID: id,
				CanonicalModelID: strings.TrimSpace(model.CanonicalModelID),
				Prompt:           prompt, Completion: completion, CacheRead: cacheRead, CacheWrite: cacheWrite,
			})
		}
	}
	// The vendor file is a JSON object, so its iteration order is not defined. Sorting
	// first makes the stored snapshot, and therefore a rebuilt catalog, reproducible.
	sort.Slice(records, func(i, j int) bool {
		if records[i].Provider != records[j].Provider {
			return records[i].Provider < records[j].Provider
		}
		return records[i].ModelID < records[j].ModelID
	})
	return NewListPriceCatalog(collapseListPriceKeys(records)), nil
}

func (r listPriceRecord) listPrice() ListPrice {
	return ListPrice{
		Provider: r.record.Provider, Region: r.record.Region,
		Prompt: r.record.Prompt, Completion: r.record.Completion,
		CacheRead: r.record.CacheRead, CacheWrite: r.record.CacheWrite,
	}
}

// Regions a maker can publish separate price lists for.
const (
	ListPriceRegionGlobal = "global"
	ListPriceRegionChina  = "cn"
)

// collapseListPriceKeys keeps one row per provider and normalized model key, which is
// the identity the stored snapshot has. An aggregator lists several resellers' copies
// of one model under its own provider name, so those rows normalize alike; keeping an
// arbitrary one of them would make the stored rate a coin toss between the copies.
// Copies that agree on the rates keep one row, and copies that disagree are dropped
// whole: there is no honest way to pick a price that belongs to both.
func collapseListPriceKeys(records []ListPriceRecord) []ListPriceRecord {
	type key struct{ provider, modelKey string }
	collapsed := make([]ListPriceRecord, 0, len(records))
	first := make(map[key]int, len(records))
	ambiguous := make(map[key]bool, 0)
	for _, record := range records {
		k := key{record.Provider, NormalizeModelKey(UpstreamSlug(record.ModelID))}
		index, seen := first[k]
		if !seen {
			first[k] = len(collapsed)
			collapsed = append(collapsed, record)
			continue
		}
		if ambiguous[k] {
			continue
		}
		if !sameListPrice(collapsed[index], record) {
			ambiguous[k] = true
			collapsed[index] = ListPriceRecord{}
		}
	}
	kept := collapsed[:0]
	for _, record := range collapsed {
		if record.Provider != "" {
			kept = append(kept, record)
		}
	}
	return kept
}

func sameListPrice(a, b ListPriceRecord) bool {
	return a.Prompt == b.Prompt && a.Completion == b.Completion &&
		a.CacheRead == b.CacheRead && a.CacheWrite == b.CacheWrite
}

// listPriceRegion reads where a provider's listing applies. A maker that sells
// through two platforms publishes two price lists and they are not the same
// offer: StepFun lists 1.05043/3.00124 on its China platform and 1/2.7 globally.
// The provider's own name says which is which.
func listPriceRegion(provider, name string) string {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	lowerProvider := strings.ToLower(strings.TrimSpace(provider))
	if strings.Contains(lowerName, "china") || strings.Contains(lowerName, ".cn") ||
		strings.HasSuffix(lowerProvider, "-cn") || lowerProvider == "zhipuai" {
		return ListPriceRegionChina
	}
	return ListPriceRegionGlobal
}

// listPriceProviders names the catalog providers that may publish a model family's
// own prices. One maker can appear under several keys — a regional platform
// (`stepfun` is StepFun (China), `stepfun-ai` is StepFun (Global)) or a
// subscription plan — so every candidate is a maybe, and the region and the
// catalog rate decide between them.
func listPriceProviders(family, author string) []string {
	switch family {
	case "openai":
		return []string{"openai"}
	case "anthropic":
		return []string{"anthropic"}
	case "deepseek":
		return []string{"deepseek"}
	case "glm":
		return []string{"zai", "zhipuai"}
	case "qwen":
		return []string{"alibaba", "alibaba-cn"}
	case "google":
		return []string{"google", "google-vertex"}
	case "xai":
		return []string{"xai"}
	case "minimax":
		return []string{"minimax", "minimax-cn"}
	case "moonshot":
		return []string{"moonshotai", "moonshotai-cn"}
	case "doubao":
		return []string{"volcengine", "byteplus"}
	case "xiaomi":
		return []string{"xiaomi"}
	case "cohere":
		return []string{"cohere"}
	case "llama":
		return []string{"meta"}
	case "mistral":
		return []string{"mistral"}
	}
	key := strings.ToLower(strings.TrimSpace(author))
	if key == "" {
		return nil
	}
	// A maker often appears under a bare key beside an `-ai` or `-cn` one; which of
	// them is the global platform varies (Alibaba's bare key is global, StepFun's is
	// China), so every candidate is collected and the region decides, not the key.
	return []string{key, key + "-ai", key + "-cn"}
}

// Corroborate returns the maker's own published rate for a model whose
// OpenRouter entry only carries a reseller rate. It refuses every case where the
// list would speak about a different model or about less than the catalog knows:
//
//   - the model must be the same version as the requested one, so a catalog entry
//     that collapses several releases onto one newer model cannot lend its price.
//     The record itself is dropped at index time when its name and its canonical
//     identity disagree, so an alias cannot smuggle a newer release in;
//   - a model that already carries tiers keeps them: endpoint windows and
//     long-context steps are precise, and a single flat list price would erase
//     them;
//   - only text models are corroborated. An image or audio generator bills per
//     image or per audio token, which a token list price would misread;
//   - a model the catalog prices at zero keeps that zero. A free rate is a statement
//     OpenRouter publishes, and a paid list price is not evidence against it.
//
// A maker that sells through separate regional platforms publishes one price list
// per region (`StepFun (China)` lists 1.05043/3.00124 where `StepFun (Global)`
// lists 1/2.7). The global list is the comparable one, because that is the platform
// OpenRouter routes through, so the region is decided before the rate: when the
// maker publishes a global list, a regional one is not considered at all, however
// far below the catalog rate it sits. Only the picked region's rate may then raise
// the catalog rate, never lower it — a list price is evidence for a floor, not a
// replacement for a cheaper verified rate.
func (c ListPriceCatalog) Corroborate(model UpstreamModel) (ListPrice, bool) {
	if len(c.byName) == 0 || len(model.Tiers) > 0 || !isTextModel(model) || model.PromptPricePer1M <= 0 || model.CompletionPer1M <= 0 {
		return ListPrice{}, false
	}
	slug := upstreamSlug(model.ID)
	version := modelVersion(slug)
	if slug == "" {
		return ListPrice{}, false
	}
	providers := listPriceProviders(modelFamilyOf(model.ID), model.Author)
	if len(providers) == 0 {
		return ListPrice{}, false
	}
	candidates := make([]listPriceRecord, 0, len(providers))
	name := NormalizeModelKey(slug)
	for _, provider := range providers {
		if record, ok := c.byName[provider][name]; ok && record.version == version {
			candidates = append(candidates, record)
		}
	}
	if len(candidates) == 0 {
		return ListPrice{}, false
	}
	// Region first: a maker's global list describes the purchase OpenRouter makes, so
	// its absence — not its price — is what allows a regional list.
	global := make([]listPriceRecord, 0, len(candidates))
	for _, candidate := range candidates {
		if !candidate.isChina() {
			global = append(global, candidate)
		}
	}
	if len(global) > 0 {
		candidates = global
	}
	// Nearest listing first within the chosen region: where a maker publishes more
	// than one, the catalog rate is the only anchor for telling them apart.
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := listPriceDistance(candidates[i].listPrice(), model), listPriceDistance(candidates[j].listPrice(), model)
		if left != right {
			return left < right
		}
		return candidates[i].record.Provider < candidates[j].record.Provider
	})
	// The first candidate that is not below the catalog rate decides. Equalling it
	// means the maker's own listing confirms what the catalog already says: nothing
	// changes, and no list provenance is recorded — continuing past that point would
	// climb to another listing for the sake of a higher number.
	for _, candidate := range candidates {
		price := candidate.listPrice()
		if price.Prompt < model.PromptPricePer1M || price.Completion < model.CompletionPer1M {
			continue
		}
		if price.Prompt == model.PromptPricePer1M && price.Completion == model.CompletionPer1M {
			return ListPrice{}, false
		}
		return price, true
	}
	return ListPrice{}, false
}

// listPriceDistance measures how far a candidate sits from the catalog rate, as a
// ratio rather than a difference so a doubling counts the same at any scale. Both
// rates are positive: a listing row with a zero rate is not decoded, and Corroborate
// refuses a model the catalog prices at zero, where no ratio exists.
func listPriceDistance(price ListPrice, model UpstreamModel) float64 {
	return math.Abs(math.Log(price.Prompt/model.PromptPricePer1M)) +
		math.Abs(math.Log(price.Completion/model.CompletionPer1M))
}

func (r listPriceRecord) isChina() bool { return r.record.Region == ListPriceRegionChina }

// isTextModel reports whether a model bills purely through text token rates. A
// mixed text/image generator may quote its output per image, and a catalog entry
// that does not state its modalities keeps the legacy token policy.
func isTextModel(model UpstreamModel) bool {
	if len(model.OutputModalities) == 0 {
		return true
	}
	return len(model.OutputModalities) == 1 && model.OutputModalities[0] == "text"
}

// withListPrice applies a corroborated list price to a catalog model, keeping
// the maker and marking the rate as a list price rather than an endpoint.
//
// All four rates come from the same listing. The raise-only rule is a floor on the
// headline prompt and completion rates; cache rates follow the listing they belong
// to, because a catalog cache rate is often not a published discount at all — it is
// the prompt rate OpenRouter falls back to when a provider publishes none. Taking
// the listing's own cache rate is therefore more accurate, not a downgrade.
func withListPrice(model UpstreamModel, price ListPrice) UpstreamModel {
	model.PromptPricePer1M = price.Prompt
	model.CompletionPer1M = price.Completion
	model.CacheReadPer1M = price.CacheRead
	model.CacheWritePer1M = price.CacheWrite
	model.Tiers = nil
	model.EndpointProvider = price.Provider
	model.EndpointTag = ListPriceTag
	return model
}

// ListPriceFetcher downloads the public list-price catalog. It is optional: a
// service whose client cannot answer keeps the rates OpenRouter publishes.
type ListPriceFetcher interface {
	FetchListPrices(context.Context) (ListPriceCatalog, error)
}

// FetchListPrices downloads and decodes models.dev's catalog. The caller stores
// the returned records; a failed download leaves the stored snapshot in place.
func (c *OpenRouterClient) FetchListPrices(ctx context.Context) (ListPriceCatalog, error) {
	if c == nil || c.client == nil {
		return ListPriceCatalog{}, fmt.Errorf("pricing client is not initialized")
	}
	body, err := remotedata.Fetch(ctx, c.client, c.listPriceURL, "oh-my-cpa-list-prices/1", listPriceMaxBytes)
	if err != nil {
		return ListPriceCatalog{}, fmt.Errorf("fetch list prices: %w", err)
	}
	return DecodeListPrices(body)
}
