package repository

import (
	"context"
	"testing"

	"github.com/oh-my-cpa/oh-my-cpa/internal/pricing"
)

func TestReplaceListPriceCatalogStoresWholeSnapshots(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()

	// An empty download is a failed read, never an instruction to empty the cache.
	if err := repo.ReplaceListPriceCatalog(ctx, nil, 1); err == nil {
		t.Fatal("an empty list-price catalog must be refused")
	}
	first := []pricing.ListPriceRecord{
		{Provider: "acme", Region: pricing.ListPriceRegionGlobal, ModelID: "acme-large", Prompt: 1, Completion: 2, CacheRead: 0.1, CacheWrite: 1},
		{Provider: "acme", Region: pricing.ListPriceRegionChina, ModelID: "acme-small", CanonicalModelID: "acme/acme-small-20260101", Prompt: 0.5, Completion: 1, CacheRead: 0.05, CacheWrite: 0.5},
	}
	if err := repo.ReplaceListPriceCatalog(ctx, first, 1000); err != nil {
		t.Fatal(err)
	}
	records, fetchedAt, err := repo.ListListPriceCatalog(ctx)
	if err != nil || fetchedAt != 1000 || len(records) != 2 {
		t.Fatalf("stored snapshot = %+v at %d (%v)", records, fetchedAt, err)
	}

	// A later download replaces the table whole rather than merging into it.
	second := []pricing.ListPriceRecord{{Provider: "acme", Region: pricing.ListPriceRegionGlobal, ModelID: "acme-large", Prompt: 3, Completion: 4, CacheRead: 0.3, CacheWrite: 3}}
	if err := repo.ReplaceListPriceCatalog(ctx, second, 2000); err != nil {
		t.Fatal(err)
	}
	records, fetchedAt, err = repo.ListListPriceCatalog(ctx)
	if err != nil || fetchedAt != 2000 || len(records) != 1 || records[0].Prompt != 3 {
		t.Fatalf("replaced snapshot = %+v at %d (%v)", records, fetchedAt, err)
	}

	// A regional price list keeps its region across the round trip, so a restart reads
	// the same choice the download made rather than silently promoting a China rate.
	if records[0].Region != pricing.ListPriceRegionGlobal {
		t.Fatalf("region not stored: %+v", records[0])
	}

	// The stored rows rebuild the same lookup the download built.
	catalog := pricing.NewListPriceCatalog(records)
	price, ok := catalog.Corroborate(pricing.UpstreamModel{
		ID: "acme/acme-large", Author: "acme", OutputModalities: []string{"text"},
		PromptPricePer1M: 1.5, CompletionPer1M: 2.5,
	})
	if !ok || price.Prompt != 3 || price.Completion != 4 || price.Provider != "acme" {
		t.Fatalf("rebuilt catalog corroboration = %+v ok=%v", price, ok)
	}
}

// A maker that sells through two regional platforms stores both lists, and a
// restart reads the global one back as global.
func TestReplaceListPriceCatalogKeepsBothRegions(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()
	records := []pricing.ListPriceRecord{
		{Provider: "stepfun", Region: pricing.ListPriceRegionChina, ModelID: "step-5", Prompt: 1.05043, Completion: 3.00124},
		{Provider: "stepfun-ai", Region: pricing.ListPriceRegionGlobal, ModelID: "step-5", Prompt: 1, Completion: 2.7},
	}
	if err := repo.ReplaceListPriceCatalog(ctx, records, 10); err != nil {
		t.Fatal(err)
	}
	stored, _, err := repo.ListListPriceCatalog(ctx)
	if err != nil || len(stored) != 2 {
		t.Fatalf("stored = %+v (%v)", stored, err)
	}
	catalog := pricing.NewListPriceCatalog(stored)
	// OpenRouter serves StepFun through its global platform, so a model that needed a
	// list price would take 1/2.7, never the China platform's 1.05043/3.00124.
	price, ok := catalog.Corroborate(pricing.UpstreamModel{
		ID: "stepfun/step-5", Author: "stepfun", OutputModalities: []string{"text"},
		PromptPricePer1M: 0.8, CompletionPer1M: 2.2,
	})
	if !ok || price.Prompt != 1 || price.Completion != 2.7 || price.Region != pricing.ListPriceRegionGlobal {
		t.Fatalf("rebuilt selection = %+v ok=%v", price, ok)
	}
}

// A download that produced no usable row is refused, so a good snapshot is not
// replaced by an empty table and a fresh fetch time.
func TestReplaceListPriceCatalogRefusesAnEmptyResult(t *testing.T) {
	t.Parallel()
	repo := usageTestRepository(t)
	ctx := context.Background()
	good := []pricing.ListPriceRecord{{Provider: "acme", ModelID: "acme/a", Prompt: 1, Completion: 2}}
	if err := repo.ReplaceListPriceCatalog(ctx, good, 1234); err != nil {
		t.Fatal(err)
	}
	// Every row is refused, so this download must not commit an empty table.
	err := repo.ReplaceListPriceCatalog(ctx, []pricing.ListPriceRecord{{Provider: "acme", ModelID: "", Prompt: 1, Completion: 2}}, 5678)
	if err == nil {
		t.Fatal("a catalog with no usable row must be refused")
	}
	records, fetchedAtMS, err := repo.ListListPriceCatalog(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || fetchedAtMS != 1234 {
		t.Fatalf("previous snapshot not preserved: %d rows, fetchedAt %d", len(records), fetchedAtMS)
	}
}
