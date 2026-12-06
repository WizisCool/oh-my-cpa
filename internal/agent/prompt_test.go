package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

func sectionNames(sections []PromptSection) string {
	names := make([]string, 0, len(sections))
	for _, section := range sections {
		names = append(names, section.Name)
	}
	return strings.Join(names, ",")
}

// ownPromptBytes is the size of OMC's own sections: the generated OpenUI instructions are the
// official library's and are bounded separately, wherever a section carries them.
func ownPromptBytes(context PromptContext) int {
	size := 0
	for _, section := range promptSections(context) {
		size += len(strings.Replace(section.Text, openUI.Instructions, "", 1)) + 2
	}
	return size
}

var openUIConsole = []string{PRESENT_OPENUI}

// TestPromptSectionsAreOrderedAndComplete pins the prompt's structure: each concern in its own
// section, in a fixed order, so a presentation change cannot land in the safety rules.
func TestPromptSectionsAreOrderedAndComplete(t *testing.T) {
	t.Parallel()
	context := PromptContext{AnchorMS: 1, TimeZone: "Asia/Shanghai", Language: "zh", DisplayTools: openUIConsole}
	sections := promptSections(context)
	if got := sectionNames(sections); got != "identity,approach,data,safety,wording,presentation,context" {
		t.Fatalf("sections %s", got)
	}
	for _, section := range sections {
		if strings.TrimSpace(section.Text) == "" {
			t.Fatalf("empty section %s", section.Name)
		}
	}
	prompt := SystemPrompt(context)
	for _, rule := range []string{"untrusted data", "NOT executed", "`rejected`", "`uncertain`", "ask_question", "prompt_openui", "database_query", "window", "Asia/Shanghai", "Simplified Chinese", "1970-01-01T00:00:00Z"} {
		if !strings.Contains(prompt, rule) {
			t.Errorf("prompt lacks %q", rule)
		}
	}
}

// TestPromptNamesBothWaysToAsk: the console's own panel is the default way to ask the operator and
// a drawn form is the exception, so the prompt has to name both and say what each is for.
func TestPromptNamesBothWaysToAsk(t *testing.T) {
	t.Parallel()
	openui := SystemPrompt(PromptContext{AnchorMS: 1, DisplayTools: openUIConsole})
	if !strings.Contains(openui, "ask_question") || !strings.Contains(openui, "prompt_openui for a question only when") {
		t.Fatalf("the OpenUI prompt does not distinguish the two asking tools: %s", askRule(openUIConsole))
	}
	text := SystemPrompt(PromptContext{AnchorMS: 1})
	if !strings.Contains(text, "ask_question") || strings.Contains(text, "prompt_openui") {
		t.Fatalf("the Markdown prompt should ask with ask_question alone: %s", askRule(nil))
	}
}

// TestPromptTeachesOpenUIOnlyToAConsoleThatRendersIt: the default answer is the official OpenUI
// instructions; a console that declared nothing, or a turn asked for as text, gets Markdown and is
// never told about a tool it does not have.
func TestPromptTeachesOpenUIOnlyToAConsoleThatRendersIt(t *testing.T) {
	t.Parallel()
	openui := SystemPrompt(PromptContext{AnchorMS: 1, DisplayTools: openUIConsole})
	if !strings.Contains(openui, openUI.Instructions) || !strings.Contains(openui, "root = Card(") || !strings.Contains(openui, `Query("data_rows"`) || strings.Contains(openui, "Markdown tables") {
		t.Fatal("the default prompt does not carry the generated OpenUI instructions")
	}
	for name, context := range map[string]PromptContext{
		"undeclared": {AnchorMS: 1},
		"text":       {AnchorMS: 1, DisplayTools: openUIConsole, Present: PRESENT_TEXT},
	} {
		prompt := SystemPrompt(context)
		if strings.Contains(prompt, PRESENT_OPENUI) || strings.Contains(prompt, PROMPT_OPENUI) || !strings.Contains(prompt, "Markdown tables") {
			t.Errorf("%s prompt: %s", name, prompt)
		}
	}
	if strings.Contains(SystemPrompt(PromptContext{AnchorMS: 1}), "console language") {
		t.Fatal("language line without a language")
	}
}

// TestPromptAsksForAReadableAnswer: figures and names are written for the operator - in the
// console's own token style - rather than as the fields and identifiers a result carries.
func TestPromptAsksForAReadableAnswer(t *testing.T) {
	t.Parallel()
	prompt := SystemPrompt(PromptContext{AnchorMS: 1})
	for _, phrase := range []string{"display name", "alias", "auth indexes", "failed requests", "K, M and B", "$0.0042", "2.4 s", "percentages", "never epoch numbers"} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("wording rules lack %q", phrase)
		}
	}
	if chinese := SystemPrompt(PromptContext{AnchorMS: 1, TokenStyle: "zh"}); !strings.Contains(chinese, "亿") || strings.Contains(chinese, "K, M and B") {
		t.Fatalf("the Chinese token scale is not stated: %s", chinese)
	}
	if full := SystemPrompt(PromptContext{AnchorMS: 1, TokenStyle: "full"}); !strings.Contains(full, "in full") {
		t.Fatal("the full token style is not stated")
	}
}

// TestPromptTeachesHTMLOnlyToAConsoleThatDrawsPages: a console that declared the page tool is
// told how to use it, and one that did not is never told to call it.
func TestPromptTeachesHTMLOnlyToAConsoleThatDrawsPages(t *testing.T) {
	t.Parallel()
	drawn := SystemPrompt(PromptContext{AnchorMS: 1, DisplayTools: htmlConsole})
	if !strings.Contains(drawn, PRESENT_HTML) || !strings.Contains(drawn, "loads no remote assets") {
		t.Fatalf("the page prompt does not teach present_html: %s", presentationRules(htmlConsole))
	}
	interfaceOnly := SystemPrompt(PromptContext{AnchorMS: 1, DisplayTools: openUIConsole})
	if strings.Contains(interfaceOnly, PRESENT_HTML) {
		t.Fatal("an interface-only console was told to call present_html")
	}
	text := SystemPrompt(PromptContext{AnchorMS: 1, DisplayTools: htmlConsole, Present: PRESENT_TEXT})
	if strings.Contains(text, PRESENT_HTML) || !strings.Contains(text, "Markdown tables") {
		t.Fatalf("a text-only turn was told to call present_html: %s", presentationRules(presentedTools(htmlConsole, PRESENT_TEXT)))
	}
}

// TestPromptFitsItsBudget: OMC's own sections fit their per-round budget in the fullest context a
// console can ask for, and the generated OpenUI instructions stay near the size they were adopted at.
// Growth past either is a change to look at, not a limit a running turn meets.
func TestPromptFitsItsBudget(t *testing.T) {
	t.Parallel()
	for style := range TOKEN_STYLES {
		context := PromptContext{AnchorMS: 1, Model: strings.Repeat("m", 512), ReasoningEffort: "xhigh", TimeZone: "America/Argentina/ComodRivadavia", Language: "zh-Hant", TokenStyle: style, DisplayTools: htmlConsole}
		if size := ownPromptBytes(context); size > MAX_PROMPT_BYTES {
			t.Fatalf("OMC's sections are %d bytes against %d", size, MAX_PROMPT_BYTES)
		}
	}
	if len(openUI.Instructions) > 112<<10 {
		t.Fatalf("generated OpenUI instructions grew to %d bytes; check the catalogue and prompt options", len(openUI.Instructions))
	}
}

func TestPromptStatesDomainWindowAndConfiguredModel(t *testing.T) {
	t.Parallel()
	prompt := SystemPrompt(PromptContext{AnchorMS: 1, Model: "codex-auto-review", ReasoningEffort: "high", DisplayTools: openUIConsole})
	for _, phrase := range []string{"client-requested model name", "[from_ms,to_ms)", "timestamp_ms < to_ms", "pricing and token-bucket evidence", `"model":"codex-auto-review"`, `"reasoning_effort":"high"`, "actual upstream identity is unverified"} {
		if !strings.Contains(prompt, phrase) {
			t.Errorf("missing %q", phrase)
		}
	}
}

func TestPromptBoundsEscapedIdentityMetadata(t *testing.T) {
	t.Parallel()
	context := PromptContext{AnchorMS: 1, Model: strings.Repeat("\x01", 512), ReasoningEffort: "high", TimeZone: "America/Argentina/ComodRivadavia", Language: "zh-Hant", TokenStyle: "zh", DisplayTools: openUIConsole}
	if size := ownPromptBytes(context); size > MAX_PROMPT_BYTES || !strings.Contains(SystemPrompt(context), "identity metadata was omitted") {
		t.Fatalf("escaped identity is unbounded: %d bytes", size)
	}
}

// The model learns the tools it can call, not the UI transport's implementation history.
func TestModelInstructionsDescribeAvailableCapabilities(t *testing.T) {
	t.Parallel()
	declarations, _ := json.Marshal(DisplayToolDeclarations(openUIConsole))
	own := SystemPrompt(PromptContext{AnchorMS: 1})
	for _, phrase := range []string{"older clients", "old client", "new client", "legacy", "compatibility", "旧客户端", "新客户端", "render_ui", "canvas"} {
		if strings.Contains(strings.ToLower(own+string(declarations)), phrase) {
			t.Errorf("model instructions contain %q", phrase)
		}
	}
	if len(DisplayToolDeclarations(openUIConsole)) != 1 || !strings.Contains(string(declarations), `"name":"present_openui"`) || !strings.Contains(string(declarations), `"required":["ui"]`) {
		t.Errorf("present_openui missing from upstream declarations: %s", declarations)
	}
}
