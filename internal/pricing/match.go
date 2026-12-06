package pricing

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// firstPartyAuthors maps a model family to the OpenRouter author namespaces that
// publish it first-hand, most authoritative first. OpenRouter namespaces a model
// by its maker, so this only decides between makers that list the same slug.
func firstPartyAuthors(family string) []string {
	switch family {
	case "openai":
		return []string{"openai"}
	case "anthropic":
		return []string{"anthropic"}
	case "google":
		return []string{"google"}
	case "xai":
		return []string{"x-ai"}
	case "glm":
		return []string{"z-ai", "thudm"}
	case "qwen":
		return []string{"qwen"}
	case "moonshot":
		return []string{"moonshotai"}
	case "deepseek":
		return []string{"deepseek"}
	case "minimax":
		return []string{"minimax"}
	case "xiaomi":
		return []string{"xiaomi"}
	case "mistral":
		return []string{"mistralai"}
	case "llama":
		return []string{"meta-llama", "meta"}
	case "cohere":
		return []string{"cohere"}
	case "doubao":
		return []string{"bytedance-seed", "bytedance"}
	default:
		return nil
	}
}

// modelFamilyOf maps a model id prefix to a family. Unknown prefixes have no
// first-party author and are ranked on match precision alone.
func modelFamilyOf(model string) string {
	identity := NormalizeModelKey(StripProviderPrefix(model))
	prefixes := []struct {
		prefix string
		family string
	}{
		{"gpt", "openai"}, {"chatgpt", "openai"}, {"o1", "openai"}, {"o3", "openai"}, {"o4", "openai"},
		{"claude", "anthropic"}, {"deepseek", "deepseek"}, {"glm", "glm"}, {"qwen", "qwen"},
		{"gemini", "google"}, {"gemma", "google"}, {"grok", "xai"}, {"minimax", "minimax"}, {"moonshot", "moonshot"},
		{"kimi", "moonshot"}, {"doubao", "doubao"}, {"seed", "doubao"}, {"mimo", "xiaomi"}, {"command", "cohere"},
		{"llama", "llama"},
	}
	for _, item := range prefixes {
		if strings.HasPrefix(identity, item.prefix) {
			return item.family
		}
	}
	for _, prefix := range []string{"mistral", "devstral", "codestral", "magistral", "ministral", "mixtral", "pixtral", "voxtral"} {
		if strings.HasPrefix(identity, prefix) {
			return "mistral"
		}
	}
	return ""
}

// NormalizeModelKey ignores case and separators but preserves numeric component
// boundaries: version 5.1 and 51 must never inherit each other's prices.
func NormalizeModelKey(value string) string {
	var key strings.Builder
	key.Grow(len(value))
	hasSeparator, wasDigit := false, false
	for _, character := range value {
		if !unicode.IsLetter(character) && !unicode.IsDigit(character) {
			hasSeparator = true
			continue
		}
		isDigit := unicode.IsDigit(character)
		if hasSeparator && wasDigit && isDigit {
			key.WriteByte('.')
		}
		key.WriteRune(unicode.ToLower(character))
		wasDigit, hasSeparator = isDigit, false
	}
	return key.String()
}

// routerVariantTags are OpenRouter/gateway routing suffixes appended to a model
// name after ':'. Unlike CPA's "provider:model" prefix, these name a routing
// modifier rather than a model slug.
var routerVariantTags = map[string]struct{}{
	"free":     {},
	"online":   {},
	"nitro":    {},
	"floor":    {},
	"exacto":   {},
	"extended": {},
	"beta":     {},
	"thinking": {},
}

func looksLikeModelBeforeColon(prefix string) bool {
	for _, r := range prefix {
		if r == '-' || (r >= '0' && r <= '9') {
			return true
		}
	}
	return false
}

// StripProviderPrefix keeps the part after the last routing separator of a CPA
// model name — CPA often routes "openai/gpt-5" or "openai:gpt-5". A ':' that
// follows a '/' ("openai/gpt-5:online") or attaches a router variant suffix to
// a model name ("gpt-5:free") is preserved as part of the model identity so
// variant tags are never collapsed into standalone model slugs.
func StripProviderPrefix(value string) string {
	slash := strings.LastIndexByte(value, '/')
	colon := strings.LastIndexByte(value, ':')
	if slash >= 0 {
		return value[slash+1:]
	}
	if colon >= 0 {
		suffix := strings.ToLower(value[colon+1:])
		if _, isVariant := routerVariantTags[suffix]; isVariant && looksLikeModelBeforeColon(value[:colon]) {
			return value
		}
		return value[colon+1:]
	}
	return value
}

// UpstreamSlug is an OpenRouter id without its author namespace.
func UpstreamSlug(id string) string { return upstreamSlug(id) }

// ModelVersion is the first number a model name carries, normalized so a dash
// and a dot between two numbers read the same.
func ModelVersion(value string) string { return modelVersion(value) }

// upstreamSlug is an OpenRouter id without its author namespace.
func upstreamSlug(id string) string {
	_, slug, found := strings.Cut(strings.TrimPrefix(id, "~"), "/")
	if !found {
		return id
	}
	return slug
}

var (
	reasoningSuffix   = regexp.MustCompile(`(?i)(?:[-_ ](?:reasoning[-_ ])?(?:none|minimal|low|medium|high|xhigh|thinking)|\((?:none|minimal|low|medium|high|xhigh|thinking)\))$`)
	dateSuffixCompact = regexp.MustCompile(`-(\d{4})(\d{2})(\d{2})$`)
	dateSuffixDashed  = regexp.MustCompile(`-(\d{4})-(\d{2})-(\d{2})$`)
	dateSuffixMonthYr = regexp.MustCompile(`-(\d{2})-(\d{4})$`)
	dateSuffixMonthDy = regexp.MustCompile(`-(\d{2})(\d{2})$`)
)

// stripDateSuffix removes one trailing release date. A four-digit suffix is only
// a date when it reads as a real month and day, so Qwen's YYMM "2507" survives.
func stripDateSuffix(value string) string {
	isDate := func(month, day string) bool {
		m, _ := strconv.Atoi(month)
		d, _ := strconv.Atoi(day)
		return m >= 1 && m <= 12 && d >= 1 && d <= 31
	}
	if match := dateSuffixCompact.FindStringSubmatch(value); match != nil && isDate(match[2], match[3]) {
		return value[:len(value)-len(match[0])]
	}
	if match := dateSuffixDashed.FindStringSubmatch(value); match != nil && isDate(match[2], match[3]) {
		return value[:len(value)-len(match[0])]
	}
	if match := dateSuffixMonthYr.FindStringSubmatch(value); match != nil && isDate(match[1], "1") {
		return value[:len(value)-len(match[0])]
	}
	if match := dateSuffixMonthDy.FindStringSubmatch(value); match != nil && isDate(match[1], match[2]) {
		return value[:len(value)-len(match[0])]
	}
	return value
}

// Catalog is one decoded OpenRouter snapshot with its lookup index.
type Catalog struct {
	FetchedAt time.Time
	Models    []UpstreamModel
	index     *catalogIndex
}

type indexedEntry struct {
	model UpstreamModel
	kind  string
}

type suggestEntry struct {
	model   UpstreamModel
	slugKey string
	tokens  map[string]struct{}
}

type catalogIndex struct {
	byID       map[string]UpstreamModel
	exact      map[string][]indexedEntry
	normalized map[string][]indexedEntry
	dated      map[string][]indexedEntry
	suggest    []suggestEntry
}

// NewCatalog indexes a snapshot once; lookups are then map reads.
func NewCatalog(models []UpstreamModel, fetchedAt time.Time) Catalog {
	index := &catalogIndex{
		byID:       make(map[string]UpstreamModel, len(models)),
		exact:      make(map[string][]indexedEntry, len(models)*2),
		normalized: make(map[string][]indexedEntry, len(models)*2),
		dated:      make(map[string][]indexedEntry, len(models)),
		suggest:    make([]suggestEntry, 0, len(models)),
	}
	add := func(target map[string][]indexedEntry, key string, entry indexedEntry) {
		if key == "" {
			return
		}
		for _, existing := range target[key] {
			if existing.model.ID == entry.model.ID {
				return
			}
		}
		target[key] = append(target[key], entry)
	}
	for _, model := range models {
		index.byID[strings.ToLower(model.ID)] = model
		slug := upstreamSlug(model.ID)
		slugNorm := NormalizeModelKey(slug)
		index.suggest = append(index.suggest, suggestEntry{
			model:   model,
			slugKey: slugNorm,
			tokens:  modelTokens(slug),
		})
		canonical := upstreamSlug(model.CanonicalSlug)
		exactKind, canonicalKind, normalizedKind, datedKind := MatchExact, MatchCanonical, MatchNormalized, MatchDateStripped
		if model.IsAlias() {
			exactKind, canonicalKind, normalizedKind, datedKind = MatchAlias, MatchAlias, MatchAlias, MatchAlias
		}
		add(index.exact, strings.ToLower(slug), indexedEntry{model, exactKind})
		if model.CanonicalSlug != "" {
			add(index.exact, strings.ToLower(canonical), indexedEntry{model, canonicalKind})
			add(index.normalized, NormalizeModelKey(canonical), indexedEntry{model, normalizedKind})
			add(index.dated, NormalizeModelKey(stripDateSuffix(canonical)), indexedEntry{model, datedKind})
		}
		add(index.normalized, slugNorm, indexedEntry{model, normalizedKind})
		add(index.dated, NormalizeModelKey(stripDateSuffix(slug)), indexedEntry{model, datedKind})
	}
	return Catalog{FetchedAt: fetchedAt, Models: models, index: index}
}

func (c *Catalog) ensureIndex() *catalogIndex {
	if c.index == nil {
		*c = NewCatalog(c.Models, c.FetchedAt)
	}
	return c.index
}

// Lookup finds an OpenRouter model by its exact id.
func (c Catalog) Lookup(id string) (UpstreamModel, bool) {
	model, ok := c.ensureIndex().byID[strings.ToLower(strings.TrimSpace(id))]
	return model, ok
}

// Match is the upstream model a CPA model resolved to and how precisely.
type Match struct {
	Model UpstreamModel
	Kind  string
}

var matchKindRank = map[string]int{
	MatchExact: 0, MatchCanonical: 1, MatchNormalized: 2, MatchDateStripped: 3, MatchAlias: 4,
}

// MatchModel resolves the strongest OpenRouter identity for a CPA model. The
// chain is: match precision (exact id, canonical slug, normalized, date-stripped,
// floating alias) → first-party author for the model's family → shorter slug →
// id. It is total, so the winner is stable across syncs. A name that only
// resembles a listed model is not matched; Suggest offers it instead.
func (c Catalog) MatchModel(model string) (Match, bool) {
	index := c.ensureIndex()
	model = strings.TrimSpace(model)
	if model == "" {
		return Match{}, false
	}
	if exact, ok := index.byID[strings.ToLower(model)]; ok {
		kind := MatchExact
		if exact.IsAlias() {
			kind = MatchAlias
		}
		return Match{Model: exact, Kind: kind}, true
	}
	suffix := StripProviderPrefix(model)
	var candidates []indexedEntry
	candidates = append(candidates, index.exact[strings.ToLower(suffix)]...)
	candidates = append(candidates, index.normalized[NormalizeModelKey(suffix)]...)
	if stripped := stripDateSuffix(suffix); stripped != suffix {
		for _, entry := range index.normalized[NormalizeModelKey(stripped)] {
			candidates = append(candidates, indexedEntry{entry.model, demoteToDated(entry.kind)})
		}
	}
	candidates = append(candidates, index.dated[NormalizeModelKey(stripDateSuffix(suffix))]...)
	if len(candidates) == 0 {
		return Match{}, false
	}
	officials := firstPartyAuthors(modelFamilyOf(model))
	officialRank := func(author string) int {
		for i, candidate := range officials {
			if candidate == author {
				return i
			}
		}
		return len(officials)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		left, right := candidates[i], candidates[j]
		if matchKindRank[left.kind] != matchKindRank[right.kind] {
			return matchKindRank[left.kind] < matchKindRank[right.kind]
		}
		if leftRank, rightRank := officialRank(left.model.Author), officialRank(right.model.Author); leftRank != rightRank {
			return leftRank < rightRank
		}
		if len(upstreamSlug(left.model.ID)) != len(upstreamSlug(right.model.ID)) {
			return len(upstreamSlug(left.model.ID)) < len(upstreamSlug(right.model.ID))
		}
		return left.model.ID < right.model.ID
	})
	return Match{Model: candidates[0].model, Kind: candidates[0].kind}, true
}

func demoteToDated(kind string) string {
	if kind == MatchAlias {
		return MatchAlias
	}
	return MatchDateStripped
}

// metadataVariantSuffixes are request-level reasoning/variant decorations a gateway
// appends to a base model name. MatchMetadata strips at most one trailing suffix for
// read-only specification lookup; automatic billing (MatchModel) never strips these.
var metadataVariantSuffixes = []string{"-thinking", "-minimal", "-low", "-medium", "-high", "-xhigh"}

// MatchMetadata resolves OpenRouter specification metadata for a CPA model identity.
//
// Unlike MatchModel (strict billing), MatchMetadata expands the identity only in forms
// that name the same underlying model: exact form -> strip one reasoning suffix ->
// strip a router `:tag` (plus one reasoning suffix on the untagged form) -> strip leading
// route namespaces segment-by-segment. Every candidate still requires an exact, canonical,
// normalized, or date-stripped MatchModel hit; fuzzy version guessing is never performed.
func (c Catalog) MatchMetadata(identity string) (UpstreamModel, bool) {
	identity = strings.TrimSpace(identity)
	if identity == "" {
		return UpstreamModel{}, false
	}
	forms := metadataCandidateForms(identity)
	// First resolve exact IDs and non-colon-prefixed forms in candidate order so an
	// original canonical/normalized match beats a stripped base, and bare router-tagged
	// identities (gpt-5:online) match their untagged base instead of treating the tag
	// as a model slug via StripProviderPrefix.
	for _, form := range forms {
		if matched, ok := c.lookupWithPrefixes(form); ok {
			return matched, true
		}
		if !strings.Contains(form, ":") {
			if match, ok := c.MatchModel(form); ok {
				return match.Model, true
			}
		}
	}
	// Fall back to CPA provider:model prefixes (openai:gpt-5, relay:gpt-5:online),
	// preferring single-colon untagged forms first and never passing `author/model:tag`
	// router tags to MatchModel.
	for _, wantSingleColon := range []bool{true, false} {
		for _, form := range forms {
			slash, colon := strings.LastIndex(form, "/"), strings.LastIndex(form, ":")
			if colon < 0 || (slash >= 0 && colon > slash) {
				continue
			}
			if wantSingleColon != (strings.Count(form, ":") == 1) {
				continue
			}
			if match, ok := c.MatchModel(form); ok {
				return match.Model, true
			}
		}
	}
	return UpstreamModel{}, false
}

func (c Catalog) lookupWithPrefixes(form string) (UpstreamModel, bool) {
	if matched, ok := c.Lookup(form); ok {
		return matched, true
	}
	for rest := form; ; {
		slash := strings.Index(rest, "/")
		if slash < 0 || slash == len(rest)-1 {
			break
		}
		rest = rest[slash+1:]
		if matched, ok := c.Lookup(rest); ok {
			return matched, true
		}
	}
	return UpstreamModel{}, false
}

func metadataCandidateForms(identity string) []string {
	forms := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	add := func(value string) {
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		forms = append(forms, value)
	}
	add(identity)
	add(stripOneMetadataReasoningSuffix(identity))
	if slash, colon := strings.LastIndex(identity, "/"), strings.LastIndex(identity, ":"); colon > slash+1 && colon < len(identity)-1 {
		untagged := identity[:colon]
		add(untagged)
		add(stripOneMetadataReasoningSuffix(untagged))
	}
	return forms
}

func stripOneMetadataReasoningSuffix(value string) string {
	lower := strings.ToLower(value)
	for _, suffix := range metadataVariantSuffixes {
		if strings.HasSuffix(lower, suffix) {
			base := value[:len(value)-len(suffix)]
			if base != "" && !strings.HasSuffix(base, "/") && !strings.HasSuffix(base, ":") {
				return base
			}
			return value
		}
	}
	return value
}

// Suggest ranks upstream models that resemble a model MatchModel could not
// resolve, such as a reasoning-effort decoration ("gpt-5.4-mini-high"). The
// console offers them for one-click adoption; they are never applied on their
// own, because resemblance is not identity.
//
// A candidate the automatic match did not confirm must be the requested name
// plus decorations a gateway appends — a release date, "latest", a reasoning
// effort — and must carry the same version number. A listed name that would have
// to gain a version or a family qualifier to become the candidate is a different
// model, so offering it here is how a lookalike gets mistaken for the model.
func (c Catalog) Suggest(model string, limit int) []UpstreamModel {
	if limit <= 0 {
		return nil
	}
	key := NormalizeModelKey(StripProviderPrefix(model))
	if len(key) < 3 {
		return nil
	}
	// Effort controls can identify a useful suggestion, but are not proof of price identity.
	base := strings.TrimSpace(reasoningSuffix.ReplaceAllString(StripProviderPrefix(model), ""))
	preferredID := ""
	if base != StripProviderPrefix(model) {
		if matched, ok := c.MatchModel(base); ok {
			preferredID = matched.Model.ID
		}
	}
	family := modelFamilyOf(model)
	officials := firstPartyAuthors(family)
	type scored struct {
		model    UpstreamModel
		prefix   int
		overlap  float64
		official bool
	}
	wanted := modelTokens(StripProviderPrefix(model))
	version := modelVersion(StripProviderPrefix(model))
	index := c.ensureIndex()
	var ranked []scored
	for _, entry := range index.suggest {
		candidate := entry.model
		prefix := commonPrefix(key, entry.slugKey)
		if candidate.ID != preferredID && (prefix < 4 || prefix*2 < len(entry.slugKey)) {
			continue
		}
		if candidate.ID != preferredID && (!sameModelVersion(version, entry.model.ID) || !suggestionAddsOnlyDecorations(wanted, entry.tokens)) {
			continue
		}
		official := false
		for _, author := range officials {
			if author == candidate.Author {
				official = true
				break
			}
		}
		if len(officials) > 0 && !official {
			continue
		}
		ranked = append(ranked, scored{candidate, prefix, tokenOverlap(wanted, entry.tokens), official})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		left, right := ranked[i], ranked[j]
		if (left.model.ID == preferredID) != (right.model.ID == preferredID) {
			return left.model.ID == preferredID
		}
		if left.model.IsAlias() != right.model.IsAlias() {
			return !left.model.IsAlias()
		}
		if left.prefix != right.prefix {
			return left.prefix > right.prefix
		}
		if left.overlap != right.overlap {
			return left.overlap > right.overlap
		}
		return left.model.ID < right.model.ID
	})
	result := make([]UpstreamModel, 0, min(limit, len(ranked)))
	for _, item := range ranked {
		if len(result) == limit {
			break
		}
		result = append(result, item.model)
	}
	return result
}

func commonPrefix(left, right string) int {
	n := min(len(left), len(right))
	for i := 0; i < n; i++ {
		if left[i] != right[i] {
			return i
		}
	}
	return n
}

var versionNumber = regexp.MustCompile(`\d+(?:[.-]\d+)*`)

// modelVersion is the first number a model name carries: the version that tells
// gpt-5.4-mini from gpt-5.1-mini and deepseek-v4.1-flash from deepseek-v4-flash.
// A dash between two numbers is the older spelling of the same version, so
// claude-3-5-sonnet reads as 3.5. A release date is not a version, so it is
// stripped first: deepseek-r1-0528 and deepseek-r1 are the same model, and leaving
// the date in would read it as version 1.0528 and refuse the match. A name that
// carries no number returns the empty string.
func modelVersion(value string) string {
	stripped := strings.ReplaceAll(versionNumber.FindString(strings.ToLower(stripDateSuffix(upstreamSlug(value)))), "-", ".")
	return stripped
}

// sameModelVersion compares the version of a requested name with a listed one.
// Two names without a version are both unversioned, which says nothing against
// them; two names with different versions are different models.
func sameModelVersion(wanted, upstreamID string) bool {
	return modelVersion(wanted) == modelVersion(upstreamID)
}

// suggestionAddsOnlyDecorations reports whether a listed slug is the requested
// model under another spelling: every word it adds is a decoration a gateway
// appends (a release date, "latest", a reasoning effort), and every word of the
// request that names the variant is still present. A candidate missing "mini" is
// a different model, so dropping is refused as firmly as adding "chat" or
// "vision" would be.
func suggestionAddsOnlyDecorations(wanted, candidate map[string]struct{}) bool {
	for token := range candidate {
		if _, shared := wanted[token]; shared || isDecorationToken(token) {
			continue
		}
		return false
	}
	for token := range wanted {
		if isDecorationToken(token) {
			continue
		}
		if _, present := candidate[token]; !present {
			return false
		}
	}
	return true
}

func isDecorationToken(token string) bool {
	switch token {
	case "latest", "none", "minimal", "low", "medium", "high", "xhigh", "thinking", "reasoning":
		return true
	}
	// A release date is appended as a number: a month-day (1017), YYMMDD (260910),
	// YYYYMMDD (20260910), or the number words of a dashed civil date
	// (2024-11-20). The model version was compared separately, so a bare number
	// left over here is a date.
	if len(token) > 8 {
		return false
	}
	for _, digit := range token {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// modelTokens splits a name into lowercase alphanumeric words.
func modelTokens(value string) map[string]struct{} {
	tokens := make(map[string]struct{})
	for _, word := range strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		tokens[word] = struct{}{}
	}
	return tokens
}

// resemblesName reports whether an upstream slug is close enough to a requested
// name that a name-similarity rank would have offered it: they share a long
// enough beginning and the listing is not far longer than the name. It answers
// what kind of link this is, never whether the two are the same model.
func resemblesName(target, upstreamID string) bool {
	key := NormalizeModelKey(StripProviderPrefix(target))
	slugKey := NormalizeModelKey(upstreamSlug(upstreamID))
	if len(key) < 4 || slugKey == "" {
		return false
	}
	prefix := commonPrefix(key, slugKey)
	return prefix >= 4 && prefix*2 >= len(slugKey)
}

func tokenOverlap(left, right map[string]struct{}) float64 {
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	shared := 0
	for token := range left {
		if _, ok := right[token]; ok {
			shared++
		}
	}
	return float64(shared) / float64(len(left)+len(right)-shared)
}
