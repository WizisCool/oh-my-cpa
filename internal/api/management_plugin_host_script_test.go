package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPluginHostScriptPathname(t *testing.T) {
	t.Parallel()
	for _, pair := range []struct{ input, expected string }{
		{`const provider = location.pathname.split('/')[4];`, `const provider = location._omcPath.split('/')[4];`},
		{`const provider = window.location.pathname.split('/')[4];`, `const provider = window.location._omcPath.split('/')[4];`},
		{`const provider = document.location.pathname.split('/')[4];`, `const provider = document.location._omcPath.split('/')[4];`},
		{`const provider = self.location.pathname.split('/')[4];`, `const provider = self.location._omcPath.split('/')[4];`},
		{`const provider = globalThis.location.pathname.split('/')[4];`, `const provider = globalThis.location._omcPath.split('/')[4];`},
		{`const provider = window['location']['pathname'].split('/')[4];`, `const provider = window['location']['_omcPath'].split('/')[4];`},
		{"const provider = `${window.location.pathname}`;", "const provider = `${window.location._omcPath}`;"},
		{`location.pathname = '/v0/resource/plugins/example/other';`, `location._omcPath = '/v0/resource/plugins/example/other';`},
		{`const a=location.pathname;const b=location.pathname;`, `const a=location._omcPath;const b=location._omcPath;`},
		{`window /* global */ . location /* path */ . pathname`, `window /* global */ . location /* path */ . _omcPath`},
		{`window?.location?.pathname`, `window?.location?._omcPath`},
		// Pathname prefix comparison keeps the native literal intact while adapting pathname.
		{`if (location.pathname.startsWith('/v0/resource/plugins/gemini-web2api/')) {}`, `if (location._omcPath.startsWith('/v0/resource/plugins/gemini-web2api/')) {}`},
		// Direct location navigation keeps source-map byte length while routing through shim aliases.
		{`location.href = '/v0/resource/plugins/example/settings';`, `location._omH = '/v0/resource/plugins/example/settings';`},
		{`window.location['href'] = '/v0/resource/plugins/example/settings';`, `window.location['_omH'] = '/v0/resource/plugins/example/settings';`},
		{`window.location = '/v0/resource/plugins/example/settings';`, `window._omcLocn = '/v0/resource/plugins/example/settings';`},
		{`location = '/v0/resource/plugins/example/settings';`, `_omcLocn = '/v0/resource/plugins/example/settings';`},
		{`document.location = '/v0/resource/plugins/example/settings';`, `document._omcLocn = '/v0/resource/plugins/example/settings';`},
		{`window.location.assign('/v0/resource/plugins/example/next');`, `window.location._omcAs('/v0/resource/plugins/example/next');`},
		{`location.replace('/v0/resource/plugins/example/login');`, `location._omcRep('/v0/resource/plugins/example/login');`},
	} {
		output, err := hostPluginScript([]byte(pair.input), "/omc/api/v1/plugin-host")
		if err != nil {
			t.Fatal(err)
		}
		if string(output) != pair.expected || len(output) != len(pair.input) {
			t.Errorf("adapted %s: got %s, want %s", pair.input, output, pair.expected)
		}
	}
}

func TestPluginHostScriptPreservesSourceMaps(t *testing.T) {
	t.Parallel()
	for _, sourceMap := range []string{
		"//# sourceMappingURL=panel.js.map",
		"/*# sourceMappingURL=panel.js.map */",
		"//# sourceMappingURL=data:application/json;base64,e30=",
	} {
		input := "\"use strict\";\r\n// plugin entry: 中文\r\nconst sample='location.pathname'; /* keep this comment */\r\nconst api='/v0/management/example';\r\nconst before=1;const route=window.location.pathname;const after=2;\r\n" + sourceMap
		expected := strings.Replace(input, "window.location.pathname", "window.location._omcPath", 1)
		output, err := hostPluginScript([]byte(input), "/omc/api/v1/plugin-host")
		if err != nil || string(output) != expected || len(output) != len(input) {
			t.Fatalf("source mapping or surrounding code changed: got %q, want %q, err=%v", output, expected, err)
		}
	}
}

func TestPluginHostScriptPreservesUnrelatedCodeAndStringComparisons(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`const example = 'window.location.pathname';`,
		`const example = /location.pathname/;`,
		"// location.pathname\nconst answer = 42;",
		"const example = `location.pathname`;",
		`const custom = other.location.pathname;`,
		`function example(location) { return location.pathname; }`,
		`function example(location) { location = '/v0/resource/plugins/x/a'; location.href = '/v0/resource/plugins/x/a'; location.assign('/v0/resource/plugins/x/b'); location.replace('/v0/resource/plugins/x/c'); }`,
		`const currentLoc = window.location;`,
		`function example(window) { return window.location.pathname; }`,
		`const location = {pathname: 'custom'}; location.pathname;`,
		`const path = location.href;`,
		`if (location.href === '/v0/resource/plugins/x/a') {}`,
		`with (custom) { location.pathname; location.href = '/v0/resource/plugins/x/a'; }`,
		`window.location["'pathname'"];`,
		`class Loader { import(spec) { return spec; } }`,
		`class C extends mixin({}) { import(x) { return x; } }`,
		`class Outer extends mixin(class Inner { import(x) { return x; } }) { import(y) { return y; } }`,
		"class Tagged extends tag`${{}}` { import(z) { return z; } }",
		`const loader = { import(spec) { return spec; } };`,
		`loader?.import('/v0/resource/plugins/example/chunk.js');`,
		`if (ok) /import(x)/.test(text);`,
		`while (ok) /import(x)/.test(text);`,
		`function localWorker(importScripts) { importScripts('/v0/resource/plugins/x/lib.js'); }`,
		// Regression #1170: JS string comparisons, route lookups, and dynamic template prefixes
		// must never be corrupted by static string rewriting.
		`function toV8PluginRouteUrl(p) { if (p.startsWith('/v0/management/')) { p = p.slice('/v0/management/'.length); } else if (p.startsWith('/v8/management/')) { p = p.slice('/v8/management/'.length); } return '/v8/management/plugin-routes/gemini-web2api/' + p; }`,
		`const ok = entry.path === '/v0/management/gemini-web2api/status' && models === '/v1/models';`,
		"const url = `${baseUrl}/v0/management/status`;",
		`function importAccounts() { return '/v0/resource/plugins/gemini-web2api/accounts'; }`,
		`obj.import('/v0/resource/plugins/example/mod.js');`,
		`const sample = "import '/v0/resource/plugins/example/mod.js'";`,
	} {
		output, err := hostPluginScript([]byte(input), "/omc/api/v1/plugin-host")
		if err != nil {
			t.Fatal(err)
		}
		if string(output) != input {
			t.Errorf("unrelated code changed:\ninput:  %s\noutput: %s", input, output)
		}
	}
}

func TestPluginHostScriptRebasesOnlyModuleSpecifiers(t *testing.T) {
	t.Parallel()
	const prefix = "/omc/api/v1/plugin-host"
	for _, pair := range []struct{ input, expected string }{
		{
			`import init from '/v0/resource/plugins/example/app.js';`,
			`import init from '/omc/api/v1/plugin-host/v0/resource/plugins/example/app.js';`,
		},
		{
			`import "/v0/resource/plugins/example/side-effect.js";`,
			`import "/omc/api/v1/plugin-host/v0/resource/plugins/example/side-effect.js";`,
		},
		{
			`export { a, b } from '/v0/resource/plugins/example/lib.js';`,
			`export { a, b } from '/omc/api/v1/plugin-host/v0/resource/plugins/example/lib.js';`,
		},
		{
			`export * from "/v0/resource/plugins/example/all.js";`,
			`export * from "/omc/api/v1/plugin-host/v0/resource/plugins/example/all.js";`,
		},
		{
			`const load = () => import('/v0/resource/plugins/example/chunk.js');`,
			`const load = () => import('/omc/api/v1/plugin-host/v0/resource/plugins/example/chunk.js');`,
		},
		{
			`const load = () => import(('/v0/resource/plugins/example/grouped.js'));`,
			`const load = () => import(('/omc/api/v1/plugin-host/v0/resource/plugins/example/grouped.js'));`,
		},
		{
			"const load = () => import(`/v0/resource/plugins/example/static.js`);",
			"const load = () => import(`/omc/api/v1/plugin-host/v0/resource/plugins/example/static.js`);",
		},
		{
			"const load = () => import(`/v0/resource/plugins/${location.pathname.split('/')[4]}/chunk.js`);",
			"const load = () => import(`/omc/api/v1/plugin-host/v0/resource/plugins/${location._omcPath.split('/')[4]}/chunk.js`);",
		},
		// Trailing whitespace before an interpolation inside a template head must be preserved.
		{
			"const load = () => import(`/v0/resource/plugins/example/chunk ${name}.js`);",
			"const load = () => import(`/omc/api/v1/plugin-host/v0/resource/plugins/example/chunk ${name}.js`);",
		},
		// Commas inside template interpolations must not prematurely end the first import argument.
		{
			"const load = () => import(`/v0/resource/plugins/example/${a,b}.js`);",
			"const load = () => import(`/omc/api/v1/plugin-host/v0/resource/plugins/example/${a,b}.js`);",
		},
		{
			"const load = () => import(`${base}/${a,b}.js`, { with: { type: 'json' } });",
			"const load = () => import(((typeof __omcImportURL===\"function\"?__omcImportURL:(u=>u))(`${base}/${a,b}.js`)), { with: { type: 'json' } });",
		},
		// Division after a non-control-flow closing parenthesis or object literal stays division,
		// while a regex after a statement block or control-flow paren is lexed as a regex.
		{
			`const ratio = (a + b) / 2; import(moduleURL);`,
			`const ratio = (a + b) / 2; import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(moduleURL)));`,
		},
		{
			`if (ok) {} /['"]/.test(text); import '/v0/resource/plugins/example/app.js';`,
			`if (ok) {} /['"]/.test(text); import '/omc/api/v1/plugin-host/v0/resource/plugins/example/app.js';`,
		},
		{
			`const n = {} / 2; import '/v0/resource/plugins/example/app.js';`,
			`const n = {} / 2; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/app.js';`,
		},
		// Contextual identifier `of`, keyword member names after `.`/`?.`, template
		// interpolations `${...}`, and async function expressions must classify `/`
		// accurately so subsequent static imports and dynamic import(expr) stay active.
		{
			`var of = 4; var q = of / 2; import '/v0/resource/plugins/example/a.js'; import(mod);`,
			`var of = 4; var q = of / 2; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/a.js'; import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(mod)));`,
		},
		{
			`for (const x of /['"]/.exec(s)) {} import '/v0/resource/plugins/example/forof.js';`,
			`for (const x of /['"]/.exec(s)) {} import '/omc/api/v1/plugin-host/v0/resource/plugins/example/forof.js';`,
		},
		{
			`for await (const x of /['"]/.exec(s)) {} import '/v0/resource/plugins/example/forawait.js';`,
			`for await (const x of /['"]/.exec(s)) {} import '/omc/api/v1/plugin-host/v0/resource/plugins/example/forawait.js';`,
		},
		{
			`var q = o.in / 2; var r = o?.return / 2; fn?.(/['"]/); p.catch(fn) / 2; import '/v0/resource/plugins/example/member.js'; import(mod);`,
			`var q = o.in / 2; var r = o?.return / 2; fn?.(/['"]/); p.catch(fn) / 2; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/member.js'; import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(mod)));`,
		},
		{
			"var q = `${/\"/.test(a)} ${/\"/.test(b)}`; import '/v0/resource/plugins/example/tpl.js'; import(mod);",
			"var q = `${/\"/.test(a)} ${/\"/.test(b)}`; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/tpl.js'; import(((typeof __omcImportURL===\"function\"?__omcImportURL:(u=>u))(mod)));",
		},
		{
			`const f = async function(){} / 2; import '/v0/resource/plugins/example/async-expr.js'; import(mod);`,
			`const f = async function(){} / 2; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/async-expr.js'; import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(mod)));`,
		},
		{
			`async function decl() {} /['"]/.test(s); import '/v0/resource/plugins/example/async-decl.js';`,
			`async function decl() {} /['"]/.test(s); import '/omc/api/v1/plugin-host/v0/resource/plugins/example/async-decl.js';`,
		},
		{
			`const obj = { class: {} / 2 }; import '/v0/resource/plugins/example/obj-class.js';`,
			`const obj = { class: {} / 2 }; import '/omc/api/v1/plugin-host/v0/resource/plugins/example/obj-class.js';`,
		},
		// Semicolonless import(url) followed by a block statement must still be wrapped.
		{
			"const url = '/v0/resource/plugins/example/chunk.js';\nimport(url)\n{ console.log('next'); }",
			"const url = '/v0/resource/plugins/example/chunk.js';\nimport(((typeof __omcImportURL===\"function\"?__omcImportURL:(u=>u))(url)))\n{ console.log('next'); }",
		},
		// ES2025 import attributes (not supported by tdewolff/parse AST) must still be rebased.
		{
			`import data from '/v0/resource/plugins/example/data.json' with { type: 'json' };`,
			`import data from '/omc/api/v1/plugin-host/v0/resource/plugins/example/data.json' with { type: 'json' };`,
		},
		// Evaluated dynamic import arguments (variables, concatenations, dynamic-base templates)
		// are wrapped at the call site without mutating the underlying string literal or shadowing globalThis.
		{
			`const moduleURL = '/v0/resource/plugins/example/panel.js'; await import(moduleURL);`,
			`const moduleURL = '/v0/resource/plugins/example/panel.js'; await import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(moduleURL)));`,
		},
		{
			`export function load(globalThis, spec) { return import(spec); }`,
			`export function load(globalThis, spec) { return import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(spec))); }`,
		},
		{
			`import('/v0/resource/plugins/example/' + name + '.js', { with: { type: 'json' } });`,
			`import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))('/v0/resource/plugins/example/' + name + '.js')), { with: { type: 'json' } });`,
		},
		{
			`import(path.replace(/,|\)/g, ''));`,
			`import(((typeof __omcImportURL==="function"?__omcImportURL:(u=>u))(path.replace(/,|\)/g, ''))));`,
		},
		// Classic worker global importScripts rebases resource literals cleanly.
		{
			`importScripts('/v0/resource/plugins/example/lib.js', '/v0/resource/plugins/example/util.js');`,
			`importScripts('/omc/api/v1/plugin-host/v0/resource/plugins/example/lib.js', '/omc/api/v1/plugin-host/v0/resource/plugins/example/util.js');`,
		},
		{
			`with (custom) { import('/v0/resource/plugins/example/mod.js'); location.pathname; }`,
			`with (custom) { import('/omc/api/v1/plugin-host/v0/resource/plugins/example/mod.js'); location.pathname; }`,
		},
		// Relative, cross-origin, and already-hosted module specifiers stay untouched.
		{`import x from './local.js';`, `import x from './local.js';`},
		{`import('./local.js');`, `import('./local.js');`},
		{`import x from 'https://cdn.example/v0/resource/plugins/example/app.js';`, `import x from 'https://cdn.example/v0/resource/plugins/example/app.js';`},
		{`import x from '/omc/api/v1/plugin-host/v0/resource/plugins/example/app.js';`, `import x from '/omc/api/v1/plugin-host/v0/resource/plugins/example/app.js';`},
	} {
		output, err := hostPluginScript([]byte(pair.input), prefix)
		if err != nil {
			t.Fatalf("%s: %v", pair.input, err)
		}
		if string(output) != pair.expected {
			t.Errorf("module script %s:\ngot:  %s\nwant: %s", pair.input, output, pair.expected)
		}
	}
}

func TestPluginHostDocumentRebasesOnlyURLContextsAndAdaptsExecutableScripts(t *testing.T) {
	t.Parallel()
	const prefix = "/omc/api/v1/plugin-host"
	input := strings.Join([]string{
		`<!doctype html>`,
		`<!-- <head> /v0/management/comment -->`,
		`<html><head>`,
		`<base href="/v0/resource/plugins/example/">`,
		`<meta name="api" content="/v0/management/example">`,
		`<meta http-equiv="refresh" content="5; URL='/v0/resource/plugins/example/next'">`,
		`<link rel="stylesheet" href="/v0/resource/plugins/example/app.css">`,
		`<link rel="preload" as="image" imagesrcset="/v0/resource/plugins/example/hero.png 1x, /v0/resource/plugins/example/hero@2x.png 2x">`,
		`<style>body{background:url('/v0/resource/plugins/example/bg.png')}@import "/v0/resource/plugins/example/theme.css";.label::after{content:"/v0/management/example/status"}</style>`,
		`<script type="importmap">{"imports":{"app":"/v0/resource/plugins/example/app.js","/v0/resource/plugins/example/dep.js":"/v0/resource/plugins/example/dep.hash.js","remote":"https://cdn.example/v0/resource/plugins/example/x.js"},"scopes":{"/v0/resource/plugins/example/":{"dep":"/v0/resource/plugins/example/dep.js","/v0/resource/plugins/example/sub.js":"/v0/resource/plugins/example/sub.hash.js"}}}</script>`,
		`<script type="application/json">{"code":"location.pathname","path":"/v0/management/example/status"}</script>`,
		`<script>const inline = window.location.pathname; if (p.startsWith('/v0/management/')) p = p.slice('/v0/management/'.length); else if (p.startsWith('/v8/management/')) p = p.slice('/v8/management/'.length);</script>`,
		`<script type="module">import '/v0/resource/plugins/example/mod.js'; export const modulePath = location.pathname;</script>`,
		`<script src="/v0/resource/plugins/example/app.js"></script>`,
		`</head><body>`,
		`<p data-route="/v0/management/example/status">Endpoint: /v0/management/example/status</p>`,
		`<button onclick="if (p.startsWith('/v0/management/')) run()">Check</button>`,
		`<button onclick="location.href='/v0/resource/plugins/example/settings'; return false;">Navigate</button>`,
		`<button onclick="location.pathname; invalid {">Broken</button>`,
		`<button onclick="if (p.startsWith('/v0/management/')) run()" formaction="/v0/management/example/reset">Reset</button>`,
		`<form action="/v0/management/example/upload"><input value="/v0/management/example/status"></form>`,
		`<a href="/v0/resource/plugins/example/settings">Settings</a>`,
		`<img src="/v0/resource/plugins/example/logo.png" srcset="data:image/png;base64,AAA,BBB 1x, /v0/resource/plugins/example/logo@2x.png 2x">`,
		`<video poster="/v0/resource/plugins/example/poster.png" src="/v0/resource/plugins/example/clip.mp4"></video>`,
		`<object data="/v0/resource/plugins/example/doc.svg"></object>`,
		`<svg><image xlink:href="/v0/resource/plugins/example/icon.svg"></image></svg>`,
		`<div style="background-image:url(/v0/resource/plugins/example/tile.png)"></div>`,
		`<template><head></head><img src="/v0/resource/plugins/example/tpl.png"></template>`,
		`</body></html>`,
	}, "")

	outputBytes, err := hostPluginDocument([]byte(input), prefix)
	if err != nil {
		t.Fatal(err)
	}
	output := string(outputBytes)

	// Shim must be inserted after the real <head>, not inside the leading HTML comment.
	commentIdx := strings.Index(output, `<!-- <head> /v0/management/comment -->`)
	headIdx := strings.Index(output, `<html><head>`)
	shimIdx := strings.Index(output, `<script>(function(){var P=`)
	if commentIdx < 0 || headIdx < 0 || shimIdx != headIdx+len(`<html><head>`) {
		t.Fatalf("shim misplaced relative to comment/head: comment=%d head=%d shim=%d\n%s", commentIdx, headIdx, shimIdx, output)
	}

	for _, want := range []string{
		// Rebased browser URL contexts.
		`<base href="` + prefix + `/v0/resource/plugins/example/">`,
		`content="5; URL=&#39;` + prefix + `/v0/resource/plugins/example/next&#39;"`,
		`href="` + prefix + `/v0/resource/plugins/example/app.css"`,
		`imagesrcset="` + prefix + `/v0/resource/plugins/example/hero.png 1x, ` + prefix + `/v0/resource/plugins/example/hero@2x.png 2x"`,
		`url('` + prefix + `/v0/resource/plugins/example/bg.png')`,
		`@import "` + prefix + `/v0/resource/plugins/example/theme.css"`,
		`"app":"` + prefix + `/v0/resource/plugins/example/app.js"`,
		`"` + prefix + `/v0/resource/plugins/example/dep.js":"` + prefix + `/v0/resource/plugins/example/dep.hash.js"`,
		`"remote":"https://cdn.example/v0/resource/plugins/example/x.js"`,
		`"` + prefix + `/v0/resource/plugins/example/":{"` + prefix + `/v0/resource/plugins/example/sub.js":"` + prefix + `/v0/resource/plugins/example/sub.hash.js","dep":"` + prefix + `/v0/resource/plugins/example/dep.js"}`,
		`import '` + prefix + `/v0/resource/plugins/example/mod.js'; export const modulePath = location._omcPath;`,
		`src="` + prefix + `/v0/resource/plugins/example/app.js"`,
		`formaction="` + prefix + `/v0/management/example/reset"`,
		`action="` + prefix + `/v0/management/example/upload"`,
		`<a href="` + prefix + `/v0/resource/plugins/example/settings">`,
		`src="` + prefix + `/v0/resource/plugins/example/logo.png"`,
		`srcset="data:image/png;base64,AAA,BBB 1x, ` + prefix + `/v0/resource/plugins/example/logo@2x.png 2x"`,
		`poster="` + prefix + `/v0/resource/plugins/example/poster.png"`,
		`src="` + prefix + `/v0/resource/plugins/example/clip.mp4"`,
		`data="` + prefix + `/v0/resource/plugins/example/doc.svg"`,
		`xlink:href="` + prefix + `/v0/resource/plugins/example/icon.svg"`,
		`style="background-image:url(` + prefix + `/v0/resource/plugins/example/tile.png)"`,
		`<template><head></head><img src="` + prefix + `/v0/resource/plugins/example/tpl.png"></template>`,

		// Preserved non-URL and JS string comparison contexts.
		`<meta name="api" content="/v0/management/example">`,
		`.label::after{content:"/v0/management/example/status"}`,
		`<script type="application/json">{"code":"location.pathname","path":"/v0/management/example/status"}</script>`,
		`const inline = window.location._omcPath; if (p.startsWith('/v0/management/')) p = p.slice('/v0/management/'.length); else if (p.startsWith('/v8/management/')) p = p.slice('/v8/management/'.length);`,
		`<p data-route="/v0/management/example/status">Endpoint: /v0/management/example/status</p>`,
		`<button onclick="if (p.startsWith('/v0/management/')) run()">Check</button>`,
		`<button onclick="location._omH=&#39;/v0/resource/plugins/example/settings&#39;; return false;">Navigate</button>`,
		`<button onclick="location.pathname; invalid {">Broken</button>`,
		`onclick="if (p.startsWith(&#39;/v0/management/&#39;)) run()" formaction="` + prefix + `/v0/management/example/reset"`,
		`<input value="/v0/management/example/status">`,
	} {
		if !strings.Contains(output, want) {
			t.Errorf("missing expected output %q\nin:\n%s", want, output)
		}
	}
}

func TestPluginHostCSSRebasing(t *testing.T) {
	t.Parallel()
	const prefix = "/omc/api/v1/plugin-host"
	input := strings.Join([]string{
		`@import "/v0/resource/plugins/logger/base.css";`,
		`@import url('/v0/resource/plugins/logger/print.css') print;`,
		`@import "https://cdn.example/v0/resource/plugins/logger/ext.css";`,
		`body{background:url(/v0/resource/plugins/logger/bg.png);`,
		`  mask-image:image-set("/v0/resource/plugins/logger/m1.png" 1x, "/v0/resource/plugins/logger/m2.png" type("image/png") 2x);`,
		`  --already:url(` + prefix + `/v0/resource/plugins/logger/bg.png);}`,
		`.badge::before{content:"/v0/management/logger/status";}`,
	}, "\n")
	output := string(rebasePluginCSS([]byte(input), prefix))
	for _, want := range []string{
		`@import "` + prefix + `/v0/resource/plugins/logger/base.css";`,
		`@import url('` + prefix + `/v0/resource/plugins/logger/print.css') print;`,
		`@import "https://cdn.example/v0/resource/plugins/logger/ext.css";`,
		`background:url(` + prefix + `/v0/resource/plugins/logger/bg.png);`,
		`image-set("` + prefix + `/v0/resource/plugins/logger/m1.png" 1x, "` + prefix + `/v0/resource/plugins/logger/m2.png" type("image/png") 2x)`,
		`--already:url(` + prefix + `/v0/resource/plugins/logger/bg.png);`,
		`content:"/v0/management/logger/status";`,
	} {
		if !strings.Contains(output, want) {
			t.Errorf("CSS missing %q in:\n%s", want, output)
		}
	}
	if strings.Contains(output, prefix+prefix) {
		t.Fatalf("CSS rebased twice:\n%s", output)
	}
}

func TestPluginHostRefusesUnparseablePathnameScripts(t *testing.T) {
	t.Parallel()
	if _, err := hostPluginScript([]byte(`const path = location.pathname; function {`), "/omc/api/v1/plugin-host"); !errors.Is(err, errPluginHostAdaptation) {
		t.Fatalf("parse refusal must exclude source snippets: %v", err)
	}
}

func TestPluginHostScriptPreservesSharedInputBuffer(t *testing.T) {
	t.Parallel()
	for _, script := range []string{
		`const path = window.location.pathname;`,
		`const text = "location.pathname";`,
		`const path = location.pathname; function {`,
		`import '/v0/resource/plugins/example/mod.js';`,
	} {
		document := []byte(script + "</script><p>unchanged</p>")
		_, _ = hostPluginScript(document[:len(script)], "/omc/api/v1/plugin-host")
		if string(document) != script+"</script><p>unchanged</p>" {
			t.Fatalf("script parsing changed the HTML buffer: %q", document)
		}
	}
}

func TestPluginHostInlineScriptPreservesMarkup(t *testing.T) {
	t.Parallel()
	input := []byte(`<html data-label='a &amp; b'><head><script type="application/ld+json">{"text":"window.location.pathname"}</script></head><body><p>&lt;location.pathname&gt;</p></body></html>`)
	output, err := hostPluginInlineScripts(input)
	if err != nil || string(output) != string(input) {
		t.Fatalf("markup changed: %s, %v", output, err)
	}
}

func TestPluginHostScriptTypes(t *testing.T) {
	t.Parallel()
	for _, scriptType := range []string{"text/ecmascript", "application/ecmascript", "text/jscript", "text/javascript1.5", " TEXT/JAVASCRIPT "} {
		input := []byte(`<script type="` + scriptType + `">const path = location.pathname;</script>`)
		output, err := hostPluginInlineScripts(input)
		if err != nil || !strings.Contains(string(output), "location._omcPath") {
			t.Fatalf("executable %q was not adapted: %s, %v", scriptType, output, err)
		}
	}
	for _, scriptType := range []string{"application/json", "importmap", "text/javascript; charset=utf-8", " module ", " "} {
		input := []byte(`<script type="` + scriptType + `">const path = location.pathname;</script>`)
		output, err := hostPluginInlineScripts(input)
		if err != nil || string(output) != string(input) {
			t.Fatalf("non-executable %q was changed: %s, %v", scriptType, output, err)
		}
	}
	if !isPluginJavaScriptType(pluginHostMediaType(http.Header{"Content-Type": {"text/ecmascript; charset=utf-8"}})) {
		t.Fatal("HTTP script MIME parameters prevented adaptation")
	}
}

func TestPluginHostAdaptationRefusal(t *testing.T) {
	t.Parallel()
	writer := httptest.NewRecorder()
	writePluginHostError(writer, fmt.Errorf("synthetic private source excerpt: %w", errPluginHostAdaptation))
	var body map[string]any
	if err := json.Unmarshal(writer.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if writer.Code != http.StatusBadGateway || len(body) != 2 || body["code"] != "plugin_adaptation_refused" || body["error"] != "plugin page could not be adapted" {
		t.Fatalf("adaptation refusal: status=%d, body=%s", writer.Code, writer.Body.String())
	}
}

func TestPluginHostLegacyScriptLanguage(t *testing.T) {
	t.Parallel()
	for _, attribute := range []string{`language="JavaScript"`, `language="ecmascript"`, `type="module"`, `type=""`} {
		output, err := hostPluginInlineScripts([]byte(`<script ` + attribute + `>const path = location.pathname;</script>`))
		if err != nil || !strings.Contains(string(output), "location._omcPath") {
			t.Fatalf("executable %s was not adapted: %s, %v", attribute, output, err)
		}
	}
}
