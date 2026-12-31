package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
	"golang.org/x/net/html"
)

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\f' || b == '\r'
}

func trimASCIIWhitespace(s string) string {
	return strings.Trim(s, " \t\n\f\r")
}

func isPluginHostNativePath(s string) bool {
	if strings.HasPrefix(s, management.PluginResourcePrefix) ||
		strings.HasPrefix(s, management.PluginRoutePrefix) ||
		strings.HasPrefix(s, management.PluginRouteV8Prefix) {
		return true
	}
	if strings.HasPrefix(s, management.PluginModelsPath) {
		if len(s) == len(management.PluginModelsPath) {
			return true
		}
		switch s[len(management.PluginModelsPath)] {
		case '?', '#':
			return true
		}
	}
	return false
}

func containsPluginHostPath(body []byte) bool {
	return bytes.Contains(body, []byte(management.PluginResourcePrefix)) ||
		bytes.Contains(body, []byte(management.PluginRoutePrefix)) ||
		bytes.Contains(body, []byte(management.PluginRouteV8Prefix)) ||
		bytes.Contains(body, []byte(management.PluginModelsPath))
}

// rebasePluginURL points a root-relative CPA resource, management, or model URL
// at the console's plugin host mount without touching cross-origin, relative, or
// already-hosted URLs.
func rebasePluginURL(raw, hostPrefix string) string {
	if hostPrefix == "" {
		return raw
	}
	trimmed := trimASCIIWhitespace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, hostPrefix+"/") {
		return raw
	}
	if !isPluginHostNativePath(trimmed) {
		return raw
	}
	return hostPrefix + trimmed
}

// rebasePluginResourceURL rebases only root-relative plugin resource URLs
// (`/v0/resource/plugins/...`), used for ES module specifiers and import maps.
func rebasePluginResourceURL(raw, hostPrefix string) string {
	if hostPrefix == "" {
		return raw
	}
	trimmed := trimASCIIWhitespace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, hostPrefix+"/") {
		return raw
	}
	if !strings.HasPrefix(trimmed, management.PluginResourcePrefix) {
		return raw
	}
	return hostPrefix + trimmed
}

// rebasePluginSrcset parses an HTML srcset candidate list without breaking
// commas inside data: URLs and rebases each candidate URL pointing at CPA.
func rebasePluginSrcset(raw, hostPrefix string) string {
	if hostPrefix == "" || !containsPluginHostPath([]byte(raw)) {
		return raw
	}
	var out strings.Builder
	changed := false
	i := 0
	n := len(raw)
	for i < n {
		wsStart := i
		for i < n && (isASCIIWhitespace(raw[i]) || raw[i] == ',') {
			i++
		}
		out.WriteString(raw[wsStart:i])
		if i >= n {
			break
		}
		urlStart := i
		for i < n && !isASCIIWhitespace(raw[i]) {
			i++
		}
		urlEnd := i
		trailingCommas := ""
		if raw[urlEnd-1] == ',' {
			for urlEnd > urlStart && raw[urlEnd-1] == ',' {
				urlEnd--
			}
			trailingCommas = raw[urlEnd:i]
		}
		candidate := raw[urlStart:urlEnd]
		rebased := rebasePluginURL(candidate, hostPrefix)
		if rebased != candidate {
			changed = true
		}
		out.WriteString(rebased)
		out.WriteString(trailingCommas)
		if trailingCommas != "" {
			continue
		}
		descStart := i
		parens := 0
		for i < n {
			switch raw[i] {
			case '(':
				parens++
			case ')':
				if parens > 0 {
					parens--
				}
			case ',':
				if parens == 0 {
					i++
					goto writeDesc
				}
			}
			i++
		}
	writeDesc:
		out.WriteString(raw[descStart:i])
	}
	if !changed {
		return raw
	}
	return out.String()
}

// rebasePluginMetaRefresh rebases the redirect target of `<meta http-equiv="refresh">`.
func rebasePluginMetaRefresh(content, hostPrefix string) string {
	if hostPrefix == "" || !containsPluginHostPath([]byte(content)) {
		return content
	}
	i := 0
	for i < len(content) && isASCIIWhitespace(content[i]) {
		i++
	}
	for i < len(content) && ((content[i] >= '0' && content[i] <= '9') || content[i] == '.') {
		i++
	}
	for i < len(content) && isASCIIWhitespace(content[i]) {
		i++
	}
	if i >= len(content) || (content[i] != ';' && content[i] != ',') {
		return content
	}
	i++
	for i < len(content) && isASCIIWhitespace(content[i]) {
		i++
	}
	if len(content)-i >= 3 && strings.EqualFold(content[i:i+3], "url") {
		j := i + 3
		for j < len(content) && isASCIIWhitespace(content[j]) {
			j++
		}
		if j < len(content) && content[j] == '=' {
			i = j + 1
			for i < len(content) && isASCIIWhitespace(content[i]) {
				i++
			}
		}
	}
	if i >= len(content) {
		return content
	}
	urlStart := i
	urlEnd := len(content)
	if content[i] == '\'' || content[i] == '"' {
		quote := content[i]
		urlStart = i + 1
		if closeRel := strings.IndexByte(content[urlStart:], quote); closeRel >= 0 {
			urlEnd = urlStart + closeRel
		}
	} else {
		for urlEnd > urlStart && isASCIIWhitespace(content[urlEnd-1]) {
			urlEnd--
		}
	}
	rawURL := content[urlStart:urlEnd]
	rebased := rebasePluginURL(rawURL, hostPrefix)
	if rebased == rawURL {
		return content
	}
	return content[:urlStart] + rebased + content[urlEnd:]
}

func rebaseImportMapEntries(entries map[string]any, hostPrefix string) (map[string]any, bool) {
	rebased := make(map[string]any, len(entries))
	changed := false
	for k, v := range entries {
		nextKey := rebasePluginResourceURL(k, hostPrefix)
		if nextKey != k {
			changed = true
		}
		nextVal := v
		if target, ok := v.(string); ok {
			if rebasedTarget := rebasePluginResourceURL(target, hostPrefix); rebasedTarget != target {
				nextVal = rebasedTarget
				changed = true
			}
		}
		rebased[nextKey] = nextVal
	}
	return rebased, changed
}

// rebasePluginImportMap rebases `/v0/resource/plugins/...` entries (both URL-shaped
// specifier keys and targets, plus scope prefixes) inside a `<script type="importmap">`
// JSON payload. Malformed maps pass through untouched.
func rebasePluginImportMap(raw []byte, hostPrefix string) []byte {
	if hostPrefix == "" || !bytes.Contains(raw, []byte(management.PluginResourcePrefix)) {
		return raw
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	changed := false
	if imports, ok := doc["imports"].(map[string]any); ok {
		if nextImports, importsChanged := rebaseImportMapEntries(imports, hostPrefix); importsChanged {
			doc["imports"] = nextImports
			changed = true
		}
	}
	if scopes, ok := doc["scopes"].(map[string]any); ok {
		nextScopes := make(map[string]any, len(scopes))
		scopesChanged := false
		for scopeKey, scopeVal := range scopes {
			nextKey := rebasePluginResourceURL(scopeKey, hostPrefix)
			if nextKey != scopeKey {
				scopesChanged = true
			}
			nextVal := scopeVal
			if scopeMap, ok := scopeVal.(map[string]any); ok {
				if nextScopeMap, mapChanged := rebaseImportMapEntries(scopeMap, hostPrefix); mapChanged {
					nextVal = nextScopeMap
					scopesChanged = true
				}
			}
			nextScopes[nextKey] = nextVal
		}
		if scopesChanged {
			doc["scopes"] = nextScopes
			changed = true
		}
	}
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return encoded
}

// rebasePluginCSS lexes CSS tokens and rebases only URL-bearing constructs
// (`url(...)`, `@import "..."`, and `image-set("..." ...)`), leaving ordinary
// strings such as `content:` declarations intact.
func rebasePluginCSS(body []byte, hostPrefix string) []byte {
	if hostPrefix == "" || !containsPluginHostPath(body) {
		return body
	}
	input := parse.NewInputBytes(body)
	defer input.Restore()
	lexer := css.NewLexer(input)
	var out bytes.Buffer
	out.Grow(len(body))
	changed := false
	expectImportString := false
	imageSetDepth := 0
	for {
		tt, data := lexer.Next()
		if tt == css.ErrorToken {
			if errors.Is(lexer.Err(), io.EOF) {
				if !changed {
					return body
				}
				return out.Bytes()
			}
			return body
		}
		rewritten := data
		switch tt {
		case css.URLToken:
			rewritten = rebaseCSSURLToken(data, hostPrefix)
			expectImportString = false
		case css.AtKeywordToken:
			expectImportString = strings.EqualFold(string(data), "@import")
		case css.FunctionToken:
			expectImportString = false
			if imageSetDepth > 0 {
				imageSetDepth++
			} else if strings.EqualFold(string(data), "image-set(") || strings.EqualFold(string(data), "-webkit-image-set(") {
				imageSetDepth = 1
			}
		case css.LeftParenthesisToken:
			expectImportString = false
			if imageSetDepth > 0 {
				imageSetDepth++
			}
		case css.RightParenthesisToken:
			expectImportString = false
			if imageSetDepth > 0 {
				imageSetDepth--
			}
		case css.StringToken:
			if expectImportString || imageSetDepth == 1 {
				rewritten = rebaseCSSStringToken(data, hostPrefix)
			}
			expectImportString = false
		case css.WhitespaceToken, css.CommentToken:
			// Preserve @import lookahead across whitespace and comments.
		default:
			expectImportString = false
		}
		if !changed && !bytes.Equal(rewritten, data) {
			changed = true
		}
		out.Write(rewritten)
	}
}

func rebaseCSSURLToken(raw []byte, hostPrefix string) []byte {
	openIdx := bytes.IndexByte(raw, '(')
	closeIdx := bytes.LastIndexByte(raw, ')')
	if openIdx < 0 || closeIdx <= openIdx {
		return raw
	}
	innerStart := openIdx + 1
	innerEnd := closeIdx
	for innerStart < innerEnd && isASCIIWhitespace(raw[innerStart]) {
		innerStart++
	}
	for innerEnd > innerStart && isASCIIWhitespace(raw[innerEnd-1]) {
		innerEnd--
	}
	if innerStart >= innerEnd {
		return raw
	}
	urlStart, urlEnd := innerStart, innerEnd
	if innerEnd-innerStart >= 2 && (raw[innerStart] == '"' || raw[innerStart] == '\'') && raw[innerEnd-1] == raw[innerStart] {
		urlStart++
		urlEnd--
	}
	rawURL := string(raw[urlStart:urlEnd])
	rebased := rebasePluginURL(rawURL, hostPrefix)
	if rebased == rawURL {
		return raw
	}
	result := make([]byte, 0, len(raw)-len(rawURL)+len(rebased))
	result = append(result, raw[:urlStart]...)
	result = append(result, rebased...)
	result = append(result, raw[urlEnd:]...)
	return result
}

func rebaseCSSStringToken(raw []byte, hostPrefix string) []byte {
	if len(raw) < 2 || (raw[0] != '"' && raw[0] != '\'') || raw[len(raw)-1] != raw[0] {
		return raw
	}
	rawURL := string(raw[1 : len(raw)-1])
	rebased := rebasePluginURL(rawURL, hostPrefix)
	if rebased == rawURL {
		return raw
	}
	result := make([]byte, 0, len(rebased)+2)
	result = append(result, raw[0])
	result = append(result, rebased...)
	result = append(result, raw[len(raw)-1])
	return result
}

func isHTMLSingleURLAttr(tag, attr string) bool {
	switch attr {
	case "href":
		switch tag {
		case "a", "area", "base", "link", "image", "use", "feimage", "script":
			return true
		}
	case "xlink:href":
		switch tag {
		case "a", "image", "use", "feimage", "script":
			return true
		}
	case "src":
		switch tag {
		case "audio", "embed", "iframe", "img", "input", "script", "source", "track", "video":
			return true
		}
	case "action":
		return tag == "form"
	case "formaction":
		return tag == "button" || tag == "input"
	case "poster":
		return tag == "video"
	case "data":
		return tag == "object"
	}
	return false
}

func isHTMLSrcsetAttr(tag, attr string) bool {
	return (attr == "srcset" && (tag == "img" || tag == "source")) ||
		(attr == "imagesrcset" && tag == "link")
}

func rebaseHTMLTagAttrs(token *html.Token, hostPrefix string) bool {
	if hostPrefix == "" || len(token.Attr) == 0 {
		return false
	}
	isMetaRefresh := false
	if token.Data == "meta" {
		for _, attr := range token.Attr {
			if attr.Key == "http-equiv" && strings.EqualFold(trimASCIIWhitespace(attr.Val), "refresh") {
				isMetaRefresh = true
				break
			}
		}
	}
	changed := false
	for i := range token.Attr {
		attr := &token.Attr[i]
		switch {
		case isHTMLSingleURLAttr(token.Data, attr.Key):
			if next := rebasePluginURL(attr.Val, hostPrefix); next != attr.Val {
				attr.Val = next
				changed = true
			}
		case isHTMLSrcsetAttr(token.Data, attr.Key):
			if next := rebasePluginSrcset(attr.Val, hostPrefix); next != attr.Val {
				attr.Val = next
				changed = true
			}
		case attr.Key == "style":
			if next := string(rebasePluginCSS([]byte(attr.Val), hostPrefix)); next != attr.Val {
				attr.Val = next
				changed = true
			}
		case isMetaRefresh && attr.Key == "content":
			if next := rebasePluginMetaRefresh(attr.Val, hostPrefix); next != attr.Val {
				attr.Val = next
				changed = true
			}
		case strings.HasPrefix(attr.Key, "on") && len(attr.Key) > 2:
			if next := hostPluginInlineHandler(attr.Val, hostPrefix); next != attr.Val {
				attr.Val = next
				changed = true
			}
		}
	}
	return changed
}

type htmlScriptKind uint8

const (
	htmlScriptNone htmlScriptKind = iota
	htmlScriptExecutable
	htmlScriptImportMap
)

func classifyHTMLScriptTag(token html.Token) htmlScriptKind {
	scriptType := "text/javascript"
	language := ""
	hasType := false
	hasSource := false
	for _, attribute := range token.Attr {
		if attribute.Key == "type" && !hasType {
			scriptType = attribute.Val
			hasType = true
		}
		if attribute.Key == "language" && language == "" {
			language = attribute.Val
		}
		if attribute.Key == "src" {
			hasSource = true
		}
	}
	if hasSource {
		return htmlScriptNone
	}
	if !hasType && language != "" {
		scriptType = "text/" + language
	} else if hasType && scriptType == "" {
		scriptType = "text/javascript"
	}
	if strings.EqualFold(scriptType, "importmap") {
		return htmlScriptImportMap
	}
	if strings.EqualFold(scriptType, "module") || isPluginJavaScriptType(strings.ToLower(trimASCIIWhitespace(scriptType))) {
		return htmlScriptExecutable
	}
	return htmlScriptNone
}

// hostPluginHTML tokenizes HTML so only URL-bearing attributes, `<style>`,
// `<script type="importmap">`, and executable `<script>` AST constructs are
// adapted. Text nodes, comments, non-URL attributes, data scripts, and ordinary
// JavaScript string literals remain untouched.
func hostPluginHTML(body []byte, hostPrefix string) ([]byte, int, error) {
	tokenizer := html.NewTokenizer(bytes.NewReader(body))
	var output bytes.Buffer
	output.Grow(len(body))
	scriptKind := htmlScriptNone
	inStyle := false
	templateDepth := 0
	headEndOffset := -1
	htmlEndOffset := -1
	doctypeEndOffset := -1
	for {
		tokenType := tokenizer.Next()
		if tokenType == html.ErrorToken {
			if errors.Is(tokenizer.Err(), io.EOF) {
				insertAt := 0
				switch {
				case headEndOffset >= 0:
					insertAt = headEndOffset
				case htmlEndOffset >= 0:
					insertAt = htmlEndOffset
				case doctypeEndOffset >= 0:
					insertAt = doctypeEndOffset
				}
				return output.Bytes(), insertAt, nil
			}
			return nil, 0, errPluginHostAdaptation
		}
		raw := tokenizer.Raw()
		switch tokenType {
		case html.DoctypeToken:
			output.Write(raw)
			if templateDepth == 0 && doctypeEndOffset < 0 {
				doctypeEndOffset = output.Len()
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			token := tokenizer.Token()
			if rebaseHTMLTagAttrs(&token, hostPrefix) {
				output.WriteString(token.String())
			} else {
				output.Write(raw)
			}
			if tokenType == html.StartTagToken {
				switch token.Data {
				case "template":
					templateDepth++
				case "head":
					if templateDepth == 0 && headEndOffset < 0 {
						headEndOffset = output.Len()
					}
				case "html":
					if templateDepth == 0 && htmlEndOffset < 0 {
						htmlEndOffset = output.Len()
					}
				case "style":
					inStyle = true
				case "script":
					scriptKind = classifyHTMLScriptTag(token)
				}
			}
		case html.EndTagToken:
			token := tokenizer.Token()
			switch token.Data {
			case "template":
				if templateDepth > 0 {
					templateDepth--
				}
			case "style":
				inStyle = false
			case "script":
				scriptKind = htmlScriptNone
			}
			output.Write(raw)
		case html.TextToken:
			switch {
			case scriptKind == htmlScriptExecutable:
				adapted, err := hostPluginScript(raw, hostPrefix)
				if err != nil {
					return nil, 0, err
				}
				output.Write(adapted)
			case scriptKind == htmlScriptImportMap:
				output.Write(rebasePluginImportMap(raw, hostPrefix))
			case inStyle:
				output.Write(rebasePluginCSS(raw, hostPrefix))
			default:
				output.Write(raw)
			}
		default:
			output.Write(raw)
		}
	}
}

// hostPluginInlineScripts adapts inline executable scripts without injecting
// the host shim or rebasing static HTML URLs.
func hostPluginInlineScripts(body []byte) ([]byte, error) {
	adapted, _, err := hostPluginHTML(body, "")
	return adapted, err
}

// hostPluginDocument re-bases URL-bearing HTML/CSS/importmap contexts, adapts
// inline executable scripts via AST, and installs the runtime shim as the first
// script in the document.
func hostPluginDocument(body []byte, hostPrefix string) ([]byte, error) {
	adapted, insertAt, err := hostPluginHTML(body, hostPrefix)
	if err != nil {
		return nil, err
	}
	shim := pluginHostShim(hostPrefix)
	result := make([]byte, 0, len(adapted)+len(shim))
	result = append(result, adapted[:insertAt]...)
	result = append(result, shim...)
	return append(result, adapted[insertAt:]...), nil
}
