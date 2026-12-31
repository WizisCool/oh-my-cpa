package api

import (
	"bytes"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/cpa/management"
	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

var errPluginHostAdaptation = errors.New("plugin page could not be adapted")

type pluginScriptEdit struct {
	length      int
	replacement []byte
}

type pluginByteEdit struct {
	start       int
	end         int
	priority    int // negative for closing insertions, positive for opening insertions
	replacement []byte
}

// hostPluginScript adapts plugin JavaScript without corrupting ordinary string
// literals (such as `/v0/management/` comparisons or route prefixes):
//   - Pass 1 (scope-aware AST): rewrites global `location.pathname` (`_omcPath`),
//     `location.assign` (`_omcAs`), `location.replace` (`_omcRep`), direct
//     assignments `location.href = ...` (`_omH`), and direct assignments
//     `location = ...` / `window.location = ...` / `document.location = ...`
//     (`_omcLocn`) using equal-width aliases that preserve source-map
//     coordinates, and rebases global `importScripts(...)` resource literals.
//   - Pass 2 (ECMAScript lexer): rebases static `import`/`export ... from`
//     specifiers (including ES2025 import attributes such as `with { type: 'json' }`),
//     static/template dynamic `import(...)` resource specifiers (preserving
//     template whitespace), and wraps evaluated dynamic `import(expr)` arguments
//     with the runtime shim helper so module loading stays inside the host.
func hostPluginScript(body []byte, hostPrefix string) ([]byte, error) {
	adapted, err := hostPluginScriptAST(body, hostPrefix, true)
	if err != nil {
		return nil, err
	}
	if hostPrefix != "" && (bytes.Contains(adapted, []byte("import")) || bytes.Contains(adapted, []byte("export"))) {
		adapted = hostPluginScriptModules(adapted, hostPrefix)
	}
	return adapted, nil
}

// hostPluginInlineHandler adapts inline HTML `on*` event handler attributes in
// a function-body context so top-level `return` statements parse cleanly and a
// single malformed handler never rejects the entire document.
func hostPluginInlineHandler(handler, hostPrefix string) string {
	if !strings.Contains(handler, "location") && !strings.Contains(handler, "import") {
		return handler
	}
	const prefix = "function _omcHandler(){\n"
	const suffix = "\n}"
	wrapped := []byte(prefix + handler + suffix)
	adapted, err := hostPluginScriptAST(wrapped, hostPrefix, false)
	if err != nil {
		return handler
	}
	if hostPrefix != "" && (bytes.Contains(adapted, []byte("import")) || bytes.Contains(adapted, []byte("export"))) {
		adapted = hostPluginScriptModules(adapted, hostPrefix)
	}
	if !bytes.HasPrefix(adapted, []byte(prefix)) || !bytes.HasSuffix(adapted, []byte(suffix)) {
		return handler
	}
	return string(adapted[len(prefix) : len(adapted)-len(suffix)])
}

func hostPluginScriptAST(body []byte, hostPrefix string, failClosedOnPathname bool) ([]byte, error) {
	hasLocation := bytes.Contains(body, []byte("location"))
	hasPathname := hasLocation && bytes.Contains(body, []byte("pathname"))
	hasLocationNav := hasLocation && (bytes.Contains(body, []byte("assign")) || bytes.Contains(body, []byte("replace")) || bytes.Contains(body, []byte("href")) || bytes.Contains(body, []byte("=")))
	hasImportScripts := hostPrefix != "" && bytes.Contains(body, []byte("importScripts")) && bytes.Contains(body, []byte(management.PluginResourcePrefix))
	if !hasPathname && !hasLocationNav && !hasImportScripts {
		return body, nil
	}
	input := parse.NewInputBytes(body)
	defer input.Restore()
	tree, err := js.Parse(input, js.Options{})
	if err != nil {
		if failClosedOnPathname && hasPathname {
			// Parser errors can quote source containing secrets; never surface their text.
			return nil, errPluginHostAdaptation
		}
		return body, nil
	}
	visitor := &pluginScriptVisitor{
		hostPrefix: hostPrefix,
		edits:      make(map[*byte]pluginScriptEdit),
	}
	js.Walk(visitor, tree)
	if len(visitor.edits) == 0 {
		return body, nil
	}
	source := input.Bytes()
	var output bytes.Buffer
	output.Grow(len(source))
	remaining := len(visitor.edits)
	lastCopied := 0
	for offset := 0; offset < len(source) && remaining > 0; offset++ {
		edit, hasEdit := visitor.edits[&source[offset]]
		if !hasEdit {
			continue
		}
		if offset < lastCopied || offset+edit.length > len(source) {
			return nil, errPluginHostAdaptation
		}
		output.Write(source[lastCopied:offset])
		output.Write(edit.replacement)
		lastCopied = offset + edit.length
		remaining--
	}
	if remaining != 0 {
		return nil, errPluginHostAdaptation
	}
	output.Write(source[lastCopied:])
	return output.Bytes(), nil
}

type pluginScriptVisitor struct {
	hostPrefix string
	withDepth  int
	edits      map[*byte]pluginScriptEdit
}

func (v *pluginScriptVisitor) Enter(node js.INode) js.IVisitor {
	switch current := node.(type) {
	case *js.WithStmt:
		// A with binding is resolved dynamically, not by the parser's lexical scope.
		v.withDepth++
	case *js.BinaryExpr:
		// Only direct `=` assignments to `location.href` or page `location` navigate;
		// reads such as `const path = location.href` remain untouched.
		if v.withDepth == 0 && current.Op == js.EqToken {
			if target := locationMemberExpr(current.X, "href"); target != nil {
				v.recordFixedAlias(target, "_omH")
			} else if targetSlice := pageLocationAssignToken(current.X); len(targetSlice) == len("_omcLocn") {
				v.edits[&targetSlice[0]] = pluginScriptEdit{
					length:      len(targetSlice),
					replacement: []byte("_omcLocn"),
				}
			}
		}
	case *js.DotExpr:
		if v.withDepth == 0 && isPluginPageLocation(current.X) {
			switch pluginMemberName(current.Y) {
			case "pathname":
				v.recordFixedAlias(current.Y, "_omcPath")
			case "assign":
				v.recordFixedAlias(current.Y, "_omcAs")
			case "replace":
				v.recordFixedAlias(current.Y, "_omcRep")
			}
		}
	case *js.IndexExpr:
		if v.withDepth == 0 && isPluginPageLocation(current.X) {
			switch pluginMemberName(current.Y) {
			case "pathname":
				v.recordFixedAlias(current.Y, "_omcPath")
			case "assign":
				v.recordFixedAlias(current.Y, "_omcAs")
			case "replace":
				v.recordFixedAlias(current.Y, "_omcRep")
			}
		}
	case *js.CallExpr:
		if v.withDepth == 0 && v.hostPrefix != "" && isPluginGlobal(current.X, "importScripts") {
			for _, arg := range current.Args.List {
				if arg.Rest {
					continue
				}
				v.recordStaticResourceExpr(arg.Value)
			}
		}
	}
	return v
}

func (v *pluginScriptVisitor) Exit(node js.INode) {
	if _, isWith := node.(*js.WithStmt); isWith && v.withDepth > 0 {
		v.withDepth--
	}
}

func locationMemberExpr(expr js.IExpr, name string) js.IExpr {
	for {
		group, ok := expr.(*js.GroupExpr)
		if !ok {
			break
		}
		expr = group.X
	}
	switch member := expr.(type) {
	case *js.DotExpr:
		if pluginMemberName(member.Y) == name && isPluginPageLocation(member.X) {
			return member.Y
		}
	case *js.IndexExpr:
		if pluginMemberName(member.Y) == name && isPluginPageLocation(member.X) {
			return member.Y
		}
	}
	return nil
}

// pageLocationAssignToken returns the borrowed `location` token slice for a direct
// page-location assignment LHS (`location = ...`, `window.location = ...`,
// `self.location = ...`, `globalThis.location = ...`, or `document.location = ...`).
func pageLocationAssignToken(expr js.IExpr) []byte {
	for {
		group, ok := expr.(*js.GroupExpr)
		if !ok {
			break
		}
		expr = group.X
	}
	if isPluginGlobal(expr, "location") {
		if variable, ok := expr.(*js.Var); ok {
			return variable.Data
		}
		return nil
	}
	var object, prop js.IExpr
	switch member := expr.(type) {
	case *js.DotExpr:
		object, prop = member.X, member.Y
	case *js.IndexExpr:
		object, prop = member.X, member.Y
	default:
		return nil
	}
	if pluginMemberName(prop) != "location" {
		return nil
	}
	isPageHost := false
	for _, name := range []string{"window", "self", "globalThis", "document"} {
		if isPluginGlobal(object, name) {
			isPageHost = true
			break
		}
	}
	if !isPageHost {
		return nil
	}
	literal, ok := pluginMemberLiteral(prop)
	if !ok {
		return nil
	}
	if literal.TokenType == js.StringToken && len(literal.Data) >= 2 {
		return literal.Data[1 : len(literal.Data)-1]
	}
	if literal.TokenType == js.IdentifierToken {
		return literal.Data
	}
	return nil
}

func (v *pluginScriptVisitor) recordFixedAlias(expression js.IExpr, alias string) {
	literal, _ := pluginMemberLiteral(expression)
	data := literal.Data
	if literal.TokenType == js.StringToken {
		data = data[1 : len(data)-1]
	}
	if len(data) != len(alias) {
		return
	}
	v.edits[&data[0]] = pluginScriptEdit{
		length:      len(data),
		replacement: []byte(alias),
	}
}

func (v *pluginScriptVisitor) recordStaticResourceExpr(expr js.IExpr) {
	for {
		group, ok := expr.(*js.GroupExpr)
		if !ok {
			break
		}
		expr = group.X
	}
	if literal, ok := pluginMemberLiteral(expr); ok && literal.TokenType == js.StringToken && len(literal.Data) >= 2 {
		v.recordRawResourceSlice(literal.Data[1 : len(literal.Data)-1])
		return
	}
	if tpl, ok := pluginTemplateExpr(expr); ok && tpl.Tag == nil {
		if len(tpl.List) == 0 {
			if len(tpl.Tail) >= 2 {
				v.recordRawResourceSlice(tpl.Tail[1 : len(tpl.Tail)-1])
			}
			return
		}
		head := tpl.List[0].Value
		if len(head) >= 3 && head[0] == '`' && head[len(head)-2] == '$' && head[len(head)-1] == '{' {
			v.recordRawResourceSlice(head[1 : len(head)-2])
		}
	}
}

func (v *pluginScriptVisitor) recordRawResourceSlice(slice []byte) {
	if len(slice) == 0 {
		return
	}
	raw := string(slice)
	rebased := rebaseExactPluginResourceSpecifier(raw, v.hostPrefix)
	if rebased == raw {
		return
	}
	v.edits[&slice[0]] = pluginScriptEdit{
		length:      len(slice),
		replacement: []byte(rebased),
	}
}

// rebaseExactPluginResourceSpecifier prefixes a JS module or importScripts
// specifier starting with `/v0/resource/plugins/` without trimming surrounding
// whitespace (which is significant inside JS string and template specifiers).
func rebaseExactPluginResourceSpecifier(raw, hostPrefix string) string {
	if hostPrefix == "" || strings.HasPrefix(raw, hostPrefix+"/") {
		return raw
	}
	if !strings.HasPrefix(raw, management.PluginResourcePrefix) {
		return raw
	}
	return hostPrefix + raw
}

type jsLexToken struct {
	tt           js.TokenType
	start        int
	end          int
	data         []byte
	inMemberBody bool // true when directly inside an object literal or class body
}

type jsParenKind uint8

const (
	jsParenNormal jsParenKind = iota
	jsParenControlFlow
	jsParenFor
	jsParenFuncParams
)

type jsParenState struct {
	kind       jsParenKind
	funcIsExpr bool
}

type jsBraceKind uint8

const (
	jsBraceBlock jsBraceKind = iota
	jsBraceObjectExpr
	jsBraceClassBody
)

type jsBraceState struct {
	kind      jsBraceKind
	exprClose bool
}

type jsPendingClass struct {
	parenDepth    int
	bracketDepth  int
	braceDepth    int
	templateDepth int
	isExpr        bool
}

func isJSTriviaToken(tt js.TokenType) bool {
	return tt == js.WhitespaceToken || tt == js.LineTerminatorToken || tt == js.CommentToken || tt == js.CommentLineTerminatorToken
}

func jsPrevExpectsExpr(prev js.TokenType) bool {
	switch prev {
	case js.OpenParenToken, js.OpenBracketToken,
		js.TemplateStartToken, js.TemplateMiddleToken,
		js.CommaToken, js.ColonToken, js.QuestionToken,
		js.EqToken, js.AddEqToken, js.SubEqToken, js.MulEqToken, js.DivEqToken, js.ModEqToken, js.ExpEqToken,
		js.BitAndEqToken, js.BitOrEqToken, js.BitXorEqToken, js.LtLtEqToken, js.GtGtEqToken, js.GtGtGtEqToken,
		js.AndEqToken, js.OrEqToken, js.NullishEqToken,
		js.NotToken, js.BitNotToken, js.AddToken, js.SubToken, js.MulToken, js.DivToken, js.ModToken, js.ExpToken,
		js.BitAndToken, js.BitOrToken, js.BitXorToken, js.AndToken, js.OrToken, js.NullishToken,
		js.EqEqToken, js.EqEqEqToken, js.NotEqToken, js.NotEqEqToken,
		js.LtToken, js.LtEqToken, js.GtToken, js.GtEqToken, js.LtLtToken, js.GtGtToken, js.GtGtGtToken,
		js.EllipsisToken,
		js.ReturnToken, js.CaseToken, js.ThrowToken, js.TypeofToken, js.VoidToken, js.DeleteToken,
		js.InToken, js.InstanceofToken, js.NewToken, js.AwaitToken, js.YieldToken:
		return true
	}
	return false
}

func jsPrevAllowsExpr(prev js.TokenType, prevIsPropName, prevIsOfOperator bool) bool {
	if prevIsPropName {
		return false
	}
	if prevIsOfOperator {
		return true
	}
	return jsPrevExpectsExpr(prev)
}

func jsTokenAllowsRegExpAfter(prev js.TokenType, prevIsPropName, prevIsOfOperator, prevClosedControlParen, prevClosedStmtBlock bool) bool {
	if prevIsPropName {
		return false
	}
	if prevClosedControlParen || prevClosedStmtBlock {
		return true
	}
	if jsPrevAllowsExpr(prev, prevIsPropName, prevIsOfOperator) {
		return true
	}
	switch prev {
	case js.ErrorToken, js.OpenBraceToken, js.SemicolonToken, js.ArrowToken, js.DoToken, js.ElseToken:
		return true
	}
	return false
}

func isControlFlowParenKeyword(tt js.TokenType) bool {
	return tt == js.IfToken || tt == js.WhileToken || tt == js.ForToken || tt == js.WithToken || tt == js.CatchToken
}

func lexPluginJS(source []byte) ([]jsLexToken, bool) {
	input := parse.NewInputBytes(source)
	defer input.Restore()
	lexer := js.NewLexer(input)
	var tokens []jsLexToken
	var parenStack []jsParenState
	var braceStack []jsBraceState
	var pendingClasses []jsPendingClass
	pos := 0
	bracketDepth := 0
	templateDepth := 0
	prevTT := js.ErrorToken
	prevIsPropName := false
	prevIsOfOperator := false
	prevClosedControlParen := false
	prevClosedStmtBlock := false
	sawLineTerm := false
	pendingAsyncIsExpr := false
	pendingForParen := false
	pendingFuncParams := false
	pendingFuncIsExpr := false
	pendingFuncBody := false
	pendingFuncBodyIsExpr := false

	for {
		tt, data := lexer.Next()
		if tt == js.ErrorToken {
			if errors.Is(lexer.Err(), io.EOF) {
				return tokens, true
			}
			return nil, false
		}
		if (tt == js.DivToken || tt == js.DivEqToken) && jsTokenAllowsRegExpAfter(prevTT, prevIsPropName, prevIsOfOperator, prevClosedControlParen, prevClosedStmtBlock) {
			tt, data = lexer.RegExp()
			if tt == js.ErrorToken {
				return nil, false
			}
		}
		start := pos
		pos += len(data)
		if isJSTriviaToken(tt) {
			if tt == js.LineTerminatorToken || tt == js.CommentLineTerminatorToken {
				sawLineTerm = true
			}
			continue
		}

		prevAllowsExpr := jsPrevAllowsExpr(prevTT, prevIsPropName, prevIsOfOperator)
		isPropName := (prevTT == js.DotToken || prevTT == js.OptChainToken) &&
			tt != js.OpenParenToken && tt != js.OpenBracketToken
		inForHeader := len(parenStack) > 0 && parenStack[len(parenStack)-1].kind == jsParenFor
		isOfOperator := tt == js.OfToken && !isPropName && inForHeader &&
			!prevAllowsExpr && prevTT != js.SemicolonToken && prevTT != js.OpenParenToken &&
			prevTT != js.VarToken && prevTT != js.LetToken && prevTT != js.ConstToken

		inMemberBody := len(braceStack) > 0 && (braceStack[len(braceStack)-1].kind == jsBraceObjectExpr || braceStack[len(braceStack)-1].kind == jsBraceClassBody)
		tokens = append(tokens, jsLexToken{
			tt:           tt,
			start:        start,
			end:          pos,
			data:         data,
			inMemberBody: inMemberBody,
		})

		if len(pendingClasses) > 0 {
			top := pendingClasses[len(pendingClasses)-1]
			atHeaderDepth := top.parenDepth == len(parenStack) &&
				top.bracketDepth == bracketDepth &&
				top.braceDepth == len(braceStack) &&
				top.templateDepth == templateDepth
			if atHeaderDepth && (tt == js.ColonToken || tt == js.CommaToken || tt == js.SemicolonToken || (tt == js.OpenParenToken && prevTT == js.ClassToken)) {
				pendingClasses = pendingClasses[:len(pendingClasses)-1]
			}
		}
		if pendingFuncParams && (tt == js.ColonToken || tt == js.CommaToken || tt == js.SemicolonToken || tt == js.CloseBraceToken || tt == js.EqToken) {
			pendingFuncParams = false
		}

		closedControl := false
		closedStmtBlock := false
		nextForParen := false
		switch tt {
		case js.ForToken:
			if !isPropName {
				nextForParen = true
			}
		case js.AwaitToken:
			if pendingForParen && !isPropName {
				nextForParen = true
			}
		case js.AsyncToken:
			if !isPropName {
				pendingAsyncIsExpr = prevAllowsExpr || prevTT == js.ArrowToken
			}
		case js.ClassToken:
			if !isPropName {
				pendingClasses = append(pendingClasses, jsPendingClass{
					parenDepth:    len(parenStack),
					bracketDepth:  bracketDepth,
					braceDepth:    len(braceStack),
					templateDepth: templateDepth,
					isExpr:        prevAllowsExpr || prevTT == js.ArrowToken,
				})
			}
		case js.FunctionToken:
			if !isPropName {
				pendingFuncParams = true
				if prevTT == js.AsyncToken && !prevIsPropName && !sawLineTerm {
					pendingFuncIsExpr = pendingAsyncIsExpr
				} else {
					pendingFuncIsExpr = prevAllowsExpr || prevTT == js.ArrowToken
				}
			}
		case js.OpenBracketToken:
			bracketDepth++
		case js.CloseBracketToken:
			if bracketDepth > 0 {
				bracketDepth--
			}
		case js.TemplateStartToken:
			templateDepth++
		case js.TemplateEndToken:
			if templateDepth > 0 {
				templateDepth--
			}
		case js.OpenParenToken:
			switch {
			case pendingFuncParams:
				parenStack = append(parenStack, jsParenState{kind: jsParenFuncParams, funcIsExpr: pendingFuncIsExpr})
				pendingFuncParams = false
			case pendingForParen:
				parenStack = append(parenStack, jsParenState{kind: jsParenFor})
			case !prevIsPropName && isControlFlowParenKeyword(prevTT):
				parenStack = append(parenStack, jsParenState{kind: jsParenControlFlow})
			default:
				parenStack = append(parenStack, jsParenState{kind: jsParenNormal})
			}
		case js.CloseParenToken:
			pendingFuncBody = false
			if len(parenStack) > 0 {
				top := parenStack[len(parenStack)-1]
				parenStack = parenStack[:len(parenStack)-1]
				switch top.kind {
				case jsParenControlFlow, jsParenFor:
					closedControl = true
				case jsParenFuncParams:
					pendingFuncBody = true
					pendingFuncBodyIsExpr = top.funcIsExpr
				}
			}
		case js.OpenBraceToken:
			switch {
			case len(pendingClasses) > 0 &&
				pendingClasses[len(pendingClasses)-1].parenDepth == len(parenStack) &&
				pendingClasses[len(pendingClasses)-1].bracketDepth == bracketDepth &&
				pendingClasses[len(pendingClasses)-1].braceDepth == len(braceStack) &&
				pendingClasses[len(pendingClasses)-1].templateDepth == templateDepth:
				top := pendingClasses[len(pendingClasses)-1]
				pendingClasses = pendingClasses[:len(pendingClasses)-1]
				braceStack = append(braceStack, jsBraceState{kind: jsBraceClassBody, exprClose: top.isExpr})
			case pendingFuncBody:
				braceStack = append(braceStack, jsBraceState{kind: jsBraceBlock, exprClose: pendingFuncBodyIsExpr})
				pendingFuncBody = false
			case prevTT == js.ArrowToken:
				braceStack = append(braceStack, jsBraceState{kind: jsBraceBlock, exprClose: true})
			case prevAllowsExpr:
				braceStack = append(braceStack, jsBraceState{kind: jsBraceObjectExpr, exprClose: true})
			default:
				braceStack = append(braceStack, jsBraceState{kind: jsBraceBlock, exprClose: false})
			}
		case js.CloseBraceToken:
			if len(braceStack) > 0 {
				top := braceStack[len(braceStack)-1]
				braceStack = braceStack[:len(braceStack)-1]
				closedStmtBlock = !top.exprClose
			}
			for len(pendingClasses) > 0 && pendingClasses[len(pendingClasses)-1].braceDepth > len(braceStack) {
				pendingClasses = pendingClasses[:len(pendingClasses)-1]
			}
		}
		if tt != js.CloseParenToken && tt != js.OpenBraceToken && pendingFuncBody {
			pendingFuncBody = false
		}
		pendingForParen = nextForParen
		prevTT = tt
		prevIsPropName = isPropName
		prevIsOfOperator = isOfOperator
		prevClosedControlParen = closedControl
		prevClosedStmtBlock = closedStmtBlock
		sawLineTerm = false
	}
}

// directivePrologueEnd returns the byte offset immediately after any leading
// JavaScript directive prologue (such as `"use strict";`) so injected worker
// bootstrap code preserves strict-mode directives without forcing strict mode.
func directivePrologueEnd(source []byte) int {
	input := parse.NewInputBytes(source)
	defer input.Restore()
	lexer := js.NewLexer(input)
	pos := 0
	insertAt := 0
	inDirective := false
	for {
		tt, data := lexer.Next()
		if tt == js.ErrorToken {
			if inDirective && errors.Is(lexer.Err(), io.EOF) {
				return pos
			}
			return insertAt
		}
		start := pos
		pos += len(data)
		if isJSTriviaToken(tt) {
			if inDirective && (tt == js.LineTerminatorToken || tt == js.CommentLineTerminatorToken) {
				insertAt = start
				inDirective = false
			}
			continue
		}
		if inDirective {
			if tt == js.SemicolonToken {
				insertAt = pos
				inDirective = false
				continue
			}
			return insertAt
		}
		if tt == js.StringToken {
			inDirective = true
			continue
		}
		return insertAt
	}
}

// Use bare `typeof __omcImportURL` rather than `globalThis.__omcImportURL` so a
// plugin-local parameter or variable named `globalThis` cannot shadow or throw.
const dynamicImportWrapPrefix = `((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(`
const dynamicImportWrapSuffix = "))"

// hostPluginScriptModules uses the ECMAScript lexer to rebase static
// `import`/`export ... from` specifiers (including ES2025 import attributes)
// and dynamic `import(...)` arguments (literals, template literals, and
// runtime-evaluated expressions).
func hostPluginScriptModules(body []byte, hostPrefix string) []byte {
	tokens, ok := lexPluginJS(body)
	if !ok || len(tokens) == 0 {
		return body
	}
	var edits []pluginByteEdit
	inModuleStmt := false
	moduleBraceDepth := 0
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		prevTT := js.ErrorToken
		if i > 0 {
			prevTT = tokens[i-1].tt
		}
		if inModuleStmt {
			switch tok.tt {
			case js.OpenBraceToken:
				moduleBraceDepth++
			case js.CloseBraceToken:
				if moduleBraceDepth > 0 {
					moduleBraceDepth--
				}
			case js.SemicolonToken:
				if moduleBraceDepth == 0 {
					inModuleStmt = false
				}
			case js.FromToken:
				if moduleBraceDepth == 0 && i+1 < len(tokens) && tokens[i+1].tt == js.StringToken {
					if edit, changed := moduleQuotedStringEdit(tokens[i+1], hostPrefix); changed {
						edits = append(edits, edit)
					}
					inModuleStmt = false
					i++
					continue
				}
			}
		}

		if tok.tt == js.ExportToken && prevTT != js.DotToken && prevTT != js.OptChainToken {
			if i+1 < len(tokens) && (tokens[i+1].tt == js.MulToken || tokens[i+1].tt == js.OpenBraceToken) {
				inModuleStmt = true
				moduleBraceDepth = 0
			}
			continue
		}

		if tok.tt != js.ImportToken || prevTT == js.DotToken || prevTT == js.OptChainToken {
			continue
		}
		if i+1 >= len(tokens) {
			continue
		}
		next := tokens[i+1]
		switch next.tt {
		case js.StringToken:
			// Side-effect import: `import '/v0/resource/plugins/...'`
			if edit, changed := moduleQuotedStringEdit(next, hostPrefix); changed {
				edits = append(edits, edit)
			}
			i++
		case js.OpenParenToken:
			// Dynamic `import(...)` unless it is a method definition directly inside
			// an object literal or class body (`{ import(x) { ... } }`).
			argEndIdx, closeParenIdx, valid := findDynamicImportCallBounds(tokens, i+1)
			if !valid {
				continue
			}
			if tok.inMemberBody && closeParenIdx+1 < len(tokens) && tokens[closeParenIdx+1].tt == js.OpenBraceToken {
				continue
			}
			firstArgTokens := tokens[i+2 : argEndIdx]
			if len(firstArgTokens) == 0 || firstArgTokens[0].tt == js.EllipsisToken {
				continue
			}
			edits = append(edits, dynamicImportArgEdits(firstArgTokens, hostPrefix)...)
		case js.DotToken:
			// `import.meta`
		default:
			inModuleStmt = true
			moduleBraceDepth = 0
		}
	}
	if len(edits) == 0 {
		return body
	}
	return applyPluginByteEdits(body, edits)
}

func findDynamicImportCallBounds(tokens []jsLexToken, openParenIdx int) (firstArgEndIdx, closeParenIdx int, ok bool) {
	depth := 0
	firstArgEndIdx = -1
	for j := openParenIdx; j < len(tokens); j++ {
		switch tokens[j].tt {
		case js.OpenParenToken, js.OpenBracketToken, js.OpenBraceToken, js.TemplateStartToken:
			depth++
		case js.CloseParenToken, js.CloseBracketToken, js.CloseBraceToken, js.TemplateEndToken:
			depth--
			if depth == 0 && tokens[j].tt == js.CloseParenToken {
				if firstArgEndIdx < 0 {
					firstArgEndIdx = j
				}
				return firstArgEndIdx, j, true
			}
		case js.CommaToken:
			if depth == 1 && firstArgEndIdx < 0 {
				firstArgEndIdx = j
			}
		}
	}
	return -1, -1, false
}

func dynamicImportArgEdits(argTokens []jsLexToken, hostPrefix string) []pluginByteEdit {
	// Unwrap outer grouping parentheses around single-token literals/templates.
	inner := argTokens
	for len(inner) >= 2 && inner[0].tt == js.OpenParenToken && inner[len(inner)-1].tt == js.CloseParenToken && matchingOuterParens(inner) {
		inner = inner[1 : len(inner)-1]
	}
	if len(inner) == 0 {
		return nil
	}
	// Static string literal `import('/v0/resource/plugins/...')` or `import('./local.js')`.
	if len(inner) == 1 && inner[0].tt == js.StringToken {
		if edit, changed := moduleQuotedStringEdit(inner[0], hostPrefix); changed {
			return []pluginByteEdit{edit}
		}
		return nil
	}
	// Static untagged template literal without interpolation: ``import(`/v0/resource/plugins/...`)``.
	if len(inner) == 1 && inner[0].tt == js.TemplateToken {
		if edit, changed := moduleTemplateSliceEdit(inner[0].start+1, inner[0].end-1, inner[0].data[1:len(inner[0].data)-1], hostPrefix); changed {
			return []pluginByteEdit{edit}
		}
		return nil
	}
	// Untagged interpolated template literal starting with `/v0/resource/plugins/`:
	// rebase the head statically (preserving whitespace before `${`).
	if inner[0].tt == js.TemplateStartToken && inner[len(inner)-1].tt == js.TemplateEndToken && matchingOuterTemplate(inner) {
		head := inner[0].data
		if len(head) >= 3 && head[0] == '`' && head[len(head)-2] == '$' && head[len(head)-1] == '{' {
			if edit, changed := moduleTemplateSliceEdit(inner[0].start+1, inner[0].end-2, head[1:len(head)-2], hostPrefix); changed {
				return []pluginByteEdit{edit}
			}
		}
	}
	// Evaluated expression (variable, concatenation, function call, dynamic base template):
	// wrap with the runtime shim helper while leaving the underlying string untouched.
	start := argTokens[0].start
	end := argTokens[len(argTokens)-1].end
	return []pluginByteEdit{
		{start: start, end: start, priority: 1, replacement: []byte(dynamicImportWrapPrefix)},
		{start: end, end: end, priority: -1, replacement: []byte(dynamicImportWrapSuffix)},
	}
}

func matchingOuterParens(tokens []jsLexToken) bool {
	depth := 0
	for i, tok := range tokens {
		switch tok.tt {
		case js.OpenParenToken:
			depth++
		case js.CloseParenToken:
			depth--
			if depth == 0 {
				return i == len(tokens)-1
			}
		}
	}
	return false
}

func matchingOuterTemplate(tokens []jsLexToken) bool {
	depth := 0
	for i, tok := range tokens {
		switch tok.tt {
		case js.TemplateStartToken:
			depth++
		case js.TemplateEndToken:
			depth--
			if depth == 0 {
				return i == len(tokens)-1
			}
		}
	}
	return false
}

func moduleQuotedStringEdit(tok jsLexToken, hostPrefix string) (pluginByteEdit, bool) {
	if len(tok.data) < 2 {
		return pluginByteEdit{}, false
	}
	return moduleTemplateSliceEdit(tok.start+1, tok.end-1, tok.data[1:len(tok.data)-1], hostPrefix)
}

func moduleTemplateSliceEdit(start, end int, slice []byte, hostPrefix string) (pluginByteEdit, bool) {
	if len(slice) == 0 {
		return pluginByteEdit{}, false
	}
	raw := string(slice)
	rebased := rebaseExactPluginResourceSpecifier(raw, hostPrefix)
	if rebased == raw {
		return pluginByteEdit{}, false
	}
	return pluginByteEdit{start: start, end: end, replacement: []byte(rebased)}, true
}

func applyPluginByteEdits(source []byte, edits []pluginByteEdit) []byte {
	sort.SliceStable(edits, func(i, j int) bool {
		if edits[i].start != edits[j].start {
			return edits[i].start < edits[j].start
		}
		if edits[i].priority != edits[j].priority {
			return edits[i].priority < edits[j].priority
		}
		return edits[i].end < edits[j].end
	})
	var out bytes.Buffer
	out.Grow(len(source) + len(edits)*32)
	lastCopied := 0
	for _, edit := range edits {
		if edit.start < lastCopied || edit.end > len(source) || edit.start > edit.end {
			return source
		}
		out.Write(source[lastCopied:edit.start])
		out.Write(edit.replacement)
		lastCopied = edit.end
	}
	out.Write(source[lastCopied:])
	return out.Bytes()
}

func pluginTemplateExpr(expression js.IExpr) (js.TemplateExpr, bool) {
	switch value := expression.(type) {
	case js.TemplateExpr:
		return value, true
	case *js.TemplateExpr:
		return *value, true
	}
	return js.TemplateExpr{}, false
}

func pluginMemberLiteral(expression js.IExpr) (js.LiteralExpr, bool) {
	switch value := expression.(type) {
	case js.LiteralExpr:
		return value, true
	case *js.LiteralExpr:
		return *value, true
	}
	return js.LiteralExpr{}, false
}

func pluginMemberName(expression js.IExpr) string {
	literal, isLiteral := pluginMemberLiteral(expression)
	if !isLiteral {
		return ""
	}
	if literal.TokenType == js.StringToken {
		return string(literal.Data[1 : len(literal.Data)-1])
	}
	if literal.TokenType == js.IdentifierToken {
		return string(literal.Data)
	}
	return ""
}

func isPluginGlobal(expression js.IExpr, name string) bool {
	variable, ok := expression.(*js.Var)
	if !ok {
		return false
	}
	for variable.Link != nil {
		variable = variable.Link
	}
	return variable.Decl == js.NoDecl && string(variable.Data) == name
}

func isPluginPageLocation(expression js.IExpr) bool {
	if group, ok := expression.(*js.GroupExpr); ok {
		return isPluginPageLocation(group.X)
	}
	if isPluginGlobal(expression, "location") {
		return true
	}
	var object js.IExpr
	switch member := expression.(type) {
	case *js.DotExpr:
		if pluginMemberName(member.Y) != "location" {
			return false
		}
		object = member.X
	case *js.IndexExpr:
		if pluginMemberName(member.Y) != "location" {
			return false
		}
		object = member.X
	default:
		return false
	}
	for _, name := range []string{"window", "self", "globalThis", "document"} {
		if isPluginGlobal(object, name) {
			return true
		}
	}
	return false
}

// Match JavaScript MIME type essence values, as script[type] does in browsers.
// Unlike an HTTP Content-Type, a script type with MIME parameters is data.
func isPluginJavaScriptType(mediaType string) bool {
	switch mediaType {
	case "application/ecmascript", "application/javascript", "application/x-ecmascript", "application/x-javascript",
		"text/ecmascript", "text/javascript", "text/javascript1.0", "text/javascript1.1", "text/javascript1.2",
		"text/javascript1.3", "text/javascript1.4", "text/javascript1.5", "text/jscript", "text/livescript",
		"text/x-ecmascript", "text/x-javascript":
		return true
	}
	return false
}
