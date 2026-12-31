(function(){var P="__OMC_PLUGIN_HOST_PREFIX__";
  // Read all host globals off globalThis so prepending this shim to a worker
  // module cannot collide with module-local `const location` / `const URL` TDZs,
  // and guard installation so multi-module worker graphs install once per global.
  const root = globalThis;
  if (root.__omcPluginHostShimInstalled) return;
  Object.defineProperty(root, '__omcPluginHostShimInstalled', { value: true });
  const G = root.window || root;
  const loc = G.location || root.location;
  const URLCtor = G.URL || root.URL;
  const RequestCtor = G.Request || root.Request;
  const nav = G.navigator || root.navigator;
  const doc = G.document || root.document;
  const nativePaths = /^(?:\/v0\/resource\/plugins\/|\/v[08]\/management\/|\/v1\/models$)/;
  const managementPaths = /^\/v[08]\/management\//;
  const nativePathHint = /(?:\/v0\/resource\/plugins\/|\/v[08]\/management\/|\/v1\/models)/;
  function hostMatch(input) {
    try {
      const url = new URLCtor(input, loc.href);
      if (url.origin !== loc.origin) return null;
      const path = url.pathname.startsWith(P + '/') ? url.pathname.slice(P.length) : url.pathname;
      if (!nativePaths.test(path)) return null;
      url.pathname = P + path;
      return { href: url.href, path };
    } catch {
      return null;
    }
  }
  function hostURL(input) {
    const matched = hostMatch(input);
    return matched ? matched.href : null;
  }
  function rebaseURL(input) {
    if (typeof input !== 'string') return null;
    const trimmed = input.trim();
    if (!trimmed || trimmed.startsWith('#') || trimmed.startsWith('?')) return null;
    if (!trimmed.startsWith('/') && !/^[a-zA-Z][a-zA-Z\d+\-.]*:/.test(trimmed)) return null;
    try {
      const url = new URLCtor(trimmed, loc.href);
      if (url.origin !== loc.origin) return null;
      if (url.pathname.startsWith(P + '/')) return null;
      if (!nativePaths.test(url.pathname)) return null;
      if (trimmed.startsWith('/') && !trimmed.startsWith('//')) {
        return P + url.pathname + url.search + url.hash;
      }
      url.pathname = P + url.pathname;
      return url.href;
    } catch {
      return null;
    }
  }
  function rebaseHref(value) {
    if (value == null) return null;
    const next = rebaseURL(String(value));
    return next ? new URLCtor(next, loc.href).href : null;
  }
  function rebaseSrcset(input) {
    if (typeof input !== 'string' || !nativePathHint.test(input)) return null;
    let out = '';
    let i = 0;
    let changed = false;
    const n = input.length;
    while (i < n) {
      const wsStart = i;
      while (i < n && /[\t\n\f\r ,]/.test(input[i])) i++;
      out += input.slice(wsStart, i);
      if (i >= n) break;
      const urlStart = i;
      while (i < n && !/[\t\n\f\r ]/.test(input[i])) i++;
      let urlEnd = i;
      let trailingCommas = '';
      if (input[urlEnd - 1] === ',') {
        while (urlEnd > urlStart && input[urlEnd - 1] === ',') urlEnd--;
        trailingCommas = input.slice(urlEnd, i);
      }
      const rawUrl = input.slice(urlStart, urlEnd);
      const nextUrl = rebaseURL(rawUrl);
      if (nextUrl) {
        out += nextUrl;
        changed = true;
      } else {
        out += rawUrl;
      }
      out += trailingCommas;
      if (trailingCommas) continue;
      const descStart = i;
      let parens = 0;
      while (i < n) {
        const ch = input[i];
        if (ch === '(') parens++;
        else if (ch === ')' && parens > 0) parens--;
        else if (ch === ',' && parens === 0) {
          i++;
          break;
        }
        i++;
      }
      out += input.slice(descStart, i);
    }
    return changed ? out : null;
  }
  function isCSSIdentChar(ch) {
    return ch !== undefined && /[A-Za-z0-9_-]/.test(ch);
  }
  function unescapeCSS(str) {
    if (!str.includes('\\')) return str;
    return str.replace(/\\(?:([0-9a-fA-F]{1,6})(?:\r\n|[ \t\r\n\f])?|(\r\n|[\s\S]))/g, function(_, hex, ch) {
      if (hex) {
        const cp = parseInt(hex, 16);
        if (cp === 0 || cp > 0x10ffff || (cp >= 0xd800 && cp <= 0xdfff)) return '\uFFFD';
        return String.fromCodePoint(cp);
      }
      return ch === '\n' || ch === '\r' || ch === '\f' || ch === '\r\n' ? '' : ch;
    });
  }
  function escapeCSSQuoted(str, quote) {
    return str.replace(/\\/g, '\\\\').replace(quote === '"' ? /"/g : /'/g, '\\' + quote).replace(/\n/g, '\\a ');
  }
  function escapeCSSUnquotedURL(str) {
    return str.replace(/[\\"'()\s]/g, '\\$&');
  }
  // Scan CSS comments and quoted strings before recognizing `url(...)`,
  // `@import "..."`, or `image-set(...)` so text inside `content: "url(...)"`
  // or comments stays intact, while CSS escapes inside URLs are decoded first.
  function rebaseCSSValue(input) {
    if (typeof input !== 'string' || !nativePathHint.test(input)) return null;
    let out = '';
    let i = 0;
    let changed = false;
    let imageSetDepth = 0;
    let expectImportString = false;
    const n = input.length;
    while (i < n) {
      const ch = input[i];
      if (ch === '/' && input[i + 1] === '*') {
        const end = input.indexOf('*/', i + 2);
        const stop = end < 0 ? n : end + 2;
        out += input.slice(i, stop);
        i = stop;
        continue;
      }
      if (/[\t\n\f\r ]/.test(ch)) {
        out += ch;
        i++;
        continue;
      }
      if (ch === '"' || ch === "'") {
        let j = i + 1;
        while (j < n && input[j] !== ch) {
          if (input[j] === '\\') j++;
          j++;
        }
        const close = j < n ? j + 1 : n;
        const shouldRebaseStr = expectImportString || imageSetDepth === 1;
        expectImportString = false;
        if (shouldRebaseStr && j < n) {
          const decoded = unescapeCSS(input.slice(i + 1, j));
          const next = rebaseURL(decoded);
          if (next) {
            out += ch + escapeCSSQuoted(next, ch) + ch;
            changed = true;
            i = close;
            continue;
          }
        }
        out += input.slice(i, close);
        i = close;
        continue;
      }
      if (ch === '(') {
        expectImportString = false;
        if (imageSetDepth > 0) imageSetDepth++;
        out += ch;
        i++;
        continue;
      }
      if (ch === ')') {
        expectImportString = false;
        if (imageSetDepth > 0) imageSetDepth--;
        out += ch;
        i++;
        continue;
      }
      if (ch === '@' && !isCSSIdentChar(input[i - 1])) {
        const impMatch = /^@import\b/i.exec(input.slice(i));
        if (impMatch && !isCSSIdentChar(input[i + impMatch[0].length])) {
          out += impMatch[0];
          i += impMatch[0].length;
          expectImportString = true;
          continue;
        }
      }
      expectImportString = false;
      if (!isCSSIdentChar(input[i - 1])) {
        const rest = input.slice(i);
        const urlMatch = /^url\(\s*/i.exec(rest);
        if (urlMatch) {
          let j = i + urlMatch[0].length;
          if (j < n && (input[j] === '"' || input[j] === "'")) {
            const quote = input[j];
            let k = j + 1;
            while (k < n && input[k] !== quote) {
              if (input[k] === '\\') k++;
              k++;
            }
            if (k < n) {
              let m = k + 1;
              while (m < n && /[\t\n\f\r ]/.test(input[m])) m++;
              if (m < n && input[m] === ')') {
                const decoded = unescapeCSS(input.slice(j + 1, k));
                const next = rebaseURL(decoded);
                if (next) {
                  out += input.slice(i, j + 1) + escapeCSSQuoted(next, quote) + input.slice(k, m + 1);
                  changed = true;
                } else {
                  out += input.slice(i, m + 1);
                }
                i = m + 1;
                continue;
              }
            }
          } else {
            let k = j;
            while (k < n && input[k] !== ')' && !/[\t\n\f\r "'(]/.test(input[k])) {
              if (input[k] === '\\') {
                const esc = /^\\(?:[0-9a-fA-F]{1,6}(?:\r\n|[ \t\r\n\f])?|[\s\S])/.exec(input.slice(k, k + 9));
                k += esc ? esc[0].length : 1;
                continue;
              }
              k++;
            }
            let m = k;
            while (m < n && /[\t\n\f\r ]/.test(input[m])) m++;
            if (m < n && input[m] === ')') {
              const decoded = unescapeCSS(input.slice(j, k));
              const next = rebaseURL(decoded);
              if (next) {
                out += input.slice(i, j) + escapeCSSUnquotedURL(next) + input.slice(k, m + 1);
                changed = true;
              } else {
                out += input.slice(i, m + 1);
              }
              i = m + 1;
              continue;
            }
          }
        }
        const imgSetMatch = /^(?:-webkit-)?image-set\(/i.exec(rest);
        if (imgSetMatch) {
          out += imgSetMatch[0];
          i += imgSetMatch[0].length;
          imageSetDepth = imageSetDepth > 0 ? imageSetDepth + 1 : 1;
          continue;
        }
      }
      out += ch;
      i++;
    }
    return changed ? out : null;
  }
  function pageOwnerFor(path) {
    if (!managementPaths.test(path)) return '';
    const match = /^\/v0\/resource\/plugins\/([^/]+)\//.exec(loc._omcPath);
    return match && match[1] ? match[1] : '';
  }

  // Runtime helper consumed by adapted dynamic `import(expr)` calls.
  if (!Object.prototype.hasOwnProperty.call(root, '__omcImportURL')) {
    Object.defineProperty(root, '__omcImportURL', {
      value(input) {
        if (typeof input !== 'string' && !(URLCtor && input instanceof URLCtor)) return input;
        const next = rebaseURL(String(input));
        return next || input;
      },
    });
  }

  // Equal-width property aliases keep adapted scripts' source-map coordinates
  // intact while keeping pathname reads native and direct navigations inside the host.
  Object.defineProperty(loc, '_omcPath', {
    get() {
      return loc.pathname.startsWith(P + '/') ? loc.pathname.slice(P.length) : loc.pathname;
    },
    set(value) {
      const url = new URLCtor(loc.href);
      url.pathname = value;
      loc.pathname = new URLCtor(hostURL(url.href) || url.href).pathname;
    },
  });
  Object.defineProperty(loc, '_omH', {
    get() {
      return loc.href;
    },
    set(value) {
      const next = rebaseHref(value);
      loc.href = next || value;
    },
  });
  if (typeof loc.assign === 'function') {
    Object.defineProperty(loc, '_omcAs', {
      value(url) {
        const next = rebaseHref(url);
        return loc.assign(next || url);
      },
    });
  }
  if (typeof loc.replace === 'function') {
    Object.defineProperty(loc, '_omcRep', {
      value(url) {
        const next = rebaseHref(url);
        return loc.replace(next || url);
      },
    });
  }
  function defineLocationAlias(target) {
    if (!target || Object.prototype.hasOwnProperty.call(target, '_omcLocn')) return;
    try {
      Object.defineProperty(target, '_omcLocn', {
        get() { return loc; },
        set(value) {
          const next = rebaseHref(value);
          loc.href = next || value;
        },
      });
    } catch {}
  }
  defineLocationAlias(G);
  if (root !== G) defineLocationAlias(root);
  if (doc) defineLocationAlias(doc);

  // Pages also feed pathname back into history when removing a query-string key.
  // Keep those same-document URLs inside the host so reloads still reach OMC.
  const history = G.history;
  if (history) for (const method of ['pushState', 'replaceState']) {
    const changeState = history[method];
    history[method] = function() {
      if (arguments.length > 2 && arguments[2] != null) arguments[2] = hostURL(String(arguments[2])) || arguments[2];
      return changeState.apply(this, arguments);
    };
  }

  const nativeFetch = G.fetch;
  if (nativeFetch) G.fetch = function(input, init) {
    const matched = hostMatch(typeof input === 'string' || (URLCtor && input instanceof URLCtor) ? String(input) : input && input.url);
    if (!matched) return nativeFetch.call(this, input, init);
    const owner = pageOwnerFor(matched.path);
    if (input && input.url) {
      const requestInit = owner && ((init && init.mode === 'no-cors') || ((!init || !init.mode) && input.mode === 'no-cors'))
        ? {...init, mode: 'same-origin'}
        : init;
      const request = new RequestCtor(input, requestInit);
      const options = {};
      for (const key of ['method', 'headers', 'mode', 'credentials', 'cache', 'redirect', 'referrer', 'referrerPolicy', 'integrity', 'keepalive', 'signal']) options[key] = request[key];
      options.credentials = 'same-origin';
      if (owner) {
        // Same-origin management calls must not use no-cors, which drops X-OMC-Plugin-ID.
        if (options.mode === 'no-cors') options.mode = 'same-origin';
        const headers = new RequestCtor(matched.href, {headers: request.headers}).headers;
        if (!headers.has('X-OMC-Plugin-ID')) headers.set('X-OMC-Plugin-ID', owner);
        options.headers = headers;
      }
      // HTTP/1 cannot upload a Request's ReadableStream, even for an original JSON body.
      if (request.body) return request.arrayBuffer().then(body => nativeFetch.call(this, matched.href, {...options, body}));
      return nativeFetch.call(this, matched.href, options);
    }
    const nextInit = {...init, credentials: 'same-origin'};
    if (owner) {
      if (nextInit.mode === 'no-cors') nextInit.mode = 'same-origin';
      const headers = new RequestCtor(matched.href, init && init.headers ? {headers: init.headers} : undefined).headers;
      if (!headers.has('X-OMC-Plugin-ID')) headers.set('X-OMC-Plugin-ID', owner);
      nextInit.headers = headers;
    }
    return nativeFetch.call(this, matched.href, nextInit);
  };

  const XHR = G.XMLHttpRequest;
  if (XHR) {
    const open = XHR.prototype.open;
    const send = XHR.prototype.send;
    const setRequestHeader = XHR.prototype.setRequestHeader;
    XHR.prototype.open = function() {
      let nextOwner = '';
      if (arguments.length > 1) {
        const matched = hostMatch(String(arguments[1]));
        if (matched) {
          arguments[1] = matched.href;
          nextOwner = pageOwnerFor(matched.path);
        }
      }
      const prevOwner = this._omcOwner;
      const prevHasExplicitOwner = this._omcHasExplicitOwner;
      this._omcOwner = nextOwner;
      this._omcHasExplicitOwner = false;
      try {
        return open.apply(this, arguments);
      } catch (err) {
        this._omcOwner = prevOwner;
        this._omcHasExplicitOwner = prevHasExplicitOwner;
        throw err;
      }
    };
    if (setRequestHeader) {
      XHR.prototype.setRequestHeader = function(name) {
        const result = setRequestHeader.apply(this, arguments);
        if (String(name).toLowerCase() === 'x-omc-plugin-id') this._omcHasExplicitOwner = true;
        return result;
      };
    }
    if (send) {
      XHR.prototype.send = function() {
        if (this._omcOwner && !this._omcHasExplicitOwner && typeof setRequestHeader === 'function') {
          try { setRequestHeader.call(this, 'X-OMC-Plugin-ID', this._omcOwner); } catch {}
        }
        return send.apply(this, arguments);
      };
    }
  }

  const NativeEventSource = G.EventSource;
  if (typeof NativeEventSource === 'function') {
    G.EventSource = function(url, options) {
      const next = hostURL(String(url)) || url;
      const args = arguments.length > 1 ? [next, options] : [next];
      if (!new.target) return NativeEventSource.apply(this, args);
      return Reflect.construct(NativeEventSource, args, new.target);
    };
    G.EventSource.prototype = NativeEventSource.prototype;
    try { Object.setPrototypeOf(G.EventSource, NativeEventSource); } catch {}
  }

  const nativeImportScripts = G.importScripts;
  if (typeof nativeImportScripts === 'function') {
    G.importScripts = function() {
      const args = new Array(arguments.length);
      for (let i = 0; i < arguments.length; i++) {
        const arg = arguments[i];
        const next = arg == null ? null : rebaseURL(String(arg));
        args[i] = next || arg;
      }
      return nativeImportScripts.apply(this, args);
    };
  }

  const nativeOpen = G.open;
  if (typeof nativeOpen === 'function') {
    G.open = function() {
      if (arguments.length > 0 && arguments[0] != null) {
        const next = rebaseURL(String(arguments[0]));
        if (next) arguments[0] = next;
      }
      return nativeOpen.apply(this, arguments);
    };
  }

  if (nav && typeof nav.sendBeacon === 'function') {
    const nativeSendBeacon = nav.sendBeacon;
    nav.sendBeacon = function(url, data) {
      const next = rebaseURL(String(url));
      return nativeSendBeacon.call(this, next || url, data);
    };
  }

  for (const ctorName of ['Worker', 'SharedWorker']) {
    const NativeWorker = G[ctorName];
    if (typeof NativeWorker === 'function') {
      G[ctorName] = function(url, options) {
        const next = rebaseURL(String(url));
        const args = arguments.length > 1 ? [next || url, options] : [next || url];
        if (!new.target) return NativeWorker.apply(this, args);
        return Reflect.construct(NativeWorker, args, new.target);
      };
      G[ctorName].prototype = NativeWorker.prototype;
      try { Object.setPrototypeOf(G[ctorName], NativeWorker); } catch {}
    }
  }

  const NativeAudio = G.Audio;
  if (typeof NativeAudio === 'function') {
    G.Audio = function(src) {
      const args = Array.prototype.slice.call(arguments);
      if (args.length > 0 && args[0] != null) {
        const next = rebaseURL(String(args[0]));
        if (next) args[0] = next;
      }
      if (!new.target) return NativeAudio.apply(this, args);
      return Reflect.construct(NativeAudio, args, new.target);
    };
    G.Audio.prototype = NativeAudio.prototype;
    try { Object.setPrototypeOf(G.Audio, NativeAudio); } catch {}
  }

  // Rebase dynamically assigned resource-loading URL attributes at runtime so JS
  // string literals stay uncorrupted. Anchor `href` is intentionally deferred until
  // activation so URL-parsing tricks and SPA routers observe the native path.
  const urlAttrTags = new Map([
    ['src', new Set(['audio', 'embed', 'iframe', 'img', 'input', 'script', 'source', 'track', 'video'])],
    ['href', new Set(['area', 'base', 'link', 'image', 'use', 'feimage', 'script'])],
    ['xlink:href', new Set(['image', 'use', 'feimage', 'script'])],
    ['action', new Set(['form'])],
    ['formaction', new Set(['button', 'input'])],
    ['poster', new Set(['video'])],
    ['data', new Set(['object'])],
  ]);
  const srcsetAttrTags = new Map([
    ['srcset', new Set(['img', 'source'])],
    ['imagesrcset', new Set(['link'])],
  ]);
  const ElementProto = G.Element && G.Element.prototype;
  const nativeSetAttribute = ElementProto && typeof ElementProto.setAttribute === 'function' ? ElementProto.setAttribute : null;
  const nativeSetAttributeNS = ElementProto && typeof ElementProto.setAttributeNS === 'function' ? ElementProto.setAttributeNS : null;
  if (ElementProto) {
    if (nativeSetAttribute) {
      ElementProto.setAttribute = function(name, value) {
        const attr = String(name).toLowerCase();
        const tag = this && this.localName ? String(this.localName).toLowerCase() : '';
        const urlTags = urlAttrTags.get(attr);
        const srcsetTags = srcsetAttrTags.get(attr);
        if (urlTags && urlTags.has(tag)) {
          const next = rebaseURL(String(value));
          if (next) value = next;
        } else if (srcsetTags && srcsetTags.has(tag)) {
          const next = rebaseSrcset(String(value));
          if (next) value = next;
        } else if (attr === 'style') {
          const next = rebaseCSSValue(String(value));
          if (next) value = next;
        }
        return nativeSetAttribute.call(this, name, value);
      };
    }
    if (nativeSetAttributeNS) {
      ElementProto.setAttributeNS = function(ns, name, value) {
        const rawName = String(name).toLowerCase();
        const local = rawName.includes(':') ? rawName.slice(rawName.indexOf(':') + 1) : rawName;
        const tag = this && this.localName ? String(this.localName).toLowerCase() : '';
        const urlTags = !ns ? urlAttrTags.get(rawName) : null;
        const srcsetTags = !ns ? srcsetAttrTags.get(rawName) : null;
        if ((ns === 'http://www.w3.org/1999/xlink' && local === 'href' && urlAttrTags.get('xlink:href').has(tag)) ||
            (urlTags && urlTags.has(tag))) {
          const next = rebaseURL(String(value));
          if (next) value = next;
        } else if (srcsetTags && srcsetTags.has(tag)) {
          const next = rebaseSrcset(String(value));
          if (next) value = next;
        } else if (!ns && rawName === 'style') {
          const next = rebaseCSSValue(String(value));
          if (next) value = next;
        }
        return nativeSetAttributeNS.call(this, ns, name, value);
      };
    }
  }
  function wrapURLProp(ctorName, prop, rebaser) {
    const ctor = G[ctorName];
    const proto = ctor && ctor.prototype;
    if (!proto) return false;
    const desc = Object.getOwnPropertyDescriptor(proto, prop);
    if (!desc || !desc.set || !desc.configurable) return false;
    Object.defineProperty(proto, prop, {
      configurable: true,
      enumerable: desc.enumerable,
      get: desc.get,
      set(value) {
        const next = value == null ? null : rebaser(String(value));
        return desc.set.call(this, next || value);
      },
    });
    return true;
  }
  for (const [ctor, prop] of [
    ['HTMLImageElement', 'src'],
    ['HTMLScriptElement', 'src'],
    ['HTMLLinkElement', 'href'],
    ['HTMLIFrameElement', 'src'],
    ['HTMLSourceElement', 'src'],
    ['HTMLMediaElement', 'src'],
    ['HTMLTrackElement', 'src'],
    ['HTMLEmbedElement', 'src'],
    ['HTMLInputElement', 'src'],
    ['HTMLInputElement', 'formAction'],
    ['HTMLButtonElement', 'formAction'],
    ['HTMLFormElement', 'action'],
    ['HTMLVideoElement', 'poster'],
    ['HTMLObjectElement', 'data'],
    ['HTMLBaseElement', 'href'],
    ['HTMLAreaElement', 'href'],
  ]) wrapURLProp(ctor, prop, rebaseURL);
  for (const [ctor, prop] of [
    ['HTMLImageElement', 'srcset'],
    ['HTMLSourceElement', 'srcset'],
    ['HTMLLinkElement', 'imageSrcset'],
  ]) wrapURLProp(ctor, prop, rebaseSrcset);

  const CSSStyleProto = G.CSSStyleDeclaration && G.CSSStyleDeclaration.prototype;
  if (CSSStyleProto || (G.CSSStyleProperties && G.CSSStyleProperties.prototype)) {
    const nativeSetProperty = CSSStyleProto && CSSStyleProto.setProperty;
    if (typeof nativeSetProperty === 'function') {
      CSSStyleProto.setProperty = function(property, value, priority) {
        if (value != null) {
          const next = rebaseCSSValue(String(value));
          if (next) value = next;
        }
        return arguments.length > 2
          ? nativeSetProperty.call(this, property, value, priority)
          : nativeSetProperty.call(this, property, value);
      };
    }
    for (const prop of [
      'cssText', 'background', 'backgroundImage', 'mask', 'maskImage',
      'webkitMask', 'webkitMaskImage', 'listStyle', 'listStyleImage',
      'borderImage', 'borderImageSource', 'cursor', 'clipPath',
      'shapeOutside', 'filter', 'offsetPath',
    ]) wrapURLProp('CSSStyleProperties', prop, rebaseCSSValue) || wrapURLProp('CSSStyleDeclaration', prop, rebaseCSSValue);
  }

  for (const [ctorName, method] of [
    ['CSSStyleSheet', 'insertRule'],
    ['CSSStyleSheet', 'replace'],
    ['CSSStyleSheet', 'replaceSync'],
    ['CSSGroupingRule', 'insertRule'],
  ]) {
    const proto = G[ctorName] && G[ctorName].prototype;
    const nativeMethod = proto && proto[method];
    if (typeof nativeMethod === 'function') {
      proto[method] = function() {
        const args = Array.prototype.slice.call(arguments);
        if (args.length > 0 && args[0] != null) {
          const next = rebaseCSSValue(String(args[0]));
          if (next) args[0] = next;
        }
        return nativeMethod.apply(this, args);
      };
    }
  }

  // Rebase URL attributes in dynamically inserted HTML fragments inside an inert
  // <template> before native parsing starts resource fetches, and route dynamic
  // <style> text assignments through the CSS rebaser directly.
  const rawTextHTMLTags = new Set(['script', 'style', 'textarea', 'title', 'xmp', 'iframe', 'noembed', 'noframes', 'plaintext', 'noscript']);
  const innerHTMLDesc = ElementProto && Object.getOwnPropertyDescriptor(ElementProto, 'innerHTML');
  function isHTMLStyleElement(el) {
    if (!el) return false;
    if (el.namespaceURI && el.namespaceURI !== 'http://www.w3.org/1999/xhtml') return false;
    return el.localName ? String(el.localName).toLowerCase() === 'style' : false;
  }
  function isRewritableHTMLContext(el) {
    if (!el) return false;
    if (el.namespaceURI && el.namespaceURI !== 'http://www.w3.org/1999/xhtml') return false;
    const tag = el.localName ? String(el.localName).toLowerCase() : '';
    return !rawTextHTMLTags.has(tag);
  }
  function rebaseHTMLFragment(htmlStr) {
    if (typeof htmlStr !== 'string' || !htmlStr.includes('<') || !nativePathHint.test(htmlStr)) return null;
    if (!doc || typeof doc.createElement !== 'function' ||
        !innerHTMLDesc || !innerHTMLDesc.set || !innerHTMLDesc.get) {
      return null;
    }
    const tpl = doc.createElement('template');
    if (!tpl || !tpl.content || typeof tpl.content.querySelectorAll !== 'function') return null;
    innerHTMLDesc.set.call(tpl, htmlStr);
    let changed = false;
    function visit(rootNode) {
      for (const el of rootNode.querySelectorAll('*')) {
        const tag = el.localName ? String(el.localName).toLowerCase() : '';
        if (tag === 'template' && el.content) visit(el.content);
        if (tag === 'style' && typeof el.textContent === 'string') {
          const nextCSS = rebaseCSSValue(el.textContent);
          if (nextCSS) { el.textContent = nextCSS; changed = true; }
        }
        if (!el.attributes) continue;
        for (const attrNode of Array.from(el.attributes)) {
          const name = String(attrNode.name).toLowerCase();
          const val = String(attrNode.value);
          const urlTags = urlAttrTags.get(name);
          const srcsetTags = srcsetAttrTags.get(name);
          let next = null;
          if (urlTags && urlTags.has(tag)) next = rebaseURL(val);
          else if (srcsetTags && srcsetTags.has(tag)) next = rebaseSrcset(val);
          else if (name === 'style') next = rebaseCSSValue(val);
          if (next && next !== val) {
            if (attrNode.namespaceURI && nativeSetAttributeNS) {
              nativeSetAttributeNS.call(el, attrNode.namespaceURI, attrNode.name, next);
            } else if (nativeSetAttribute) {
              nativeSetAttribute.call(el, attrNode.name, next);
            } else {
              el.setAttribute(attrNode.name, next);
            }
            changed = true;
          }
        }
      }
    }
    visit(tpl.content);
    return changed ? innerHTMLDesc.get.call(tpl) : null;
  }
  function isRewritableOuterHTMLContext(el) {
    if (!el) return false;
    if (el.parentElement) return isRewritableHTMLContext(el.parentElement);
    const parent = el.parentNode;
    if (!parent) return false;
    return parent.nodeType === 11 ||
      (typeof G.ShadowRoot === 'function' && parent instanceof G.ShadowRoot) ||
      (typeof G.DocumentFragment === 'function' && parent instanceof G.DocumentFragment);
  }
  if (ElementProto && innerHTMLDesc && innerHTMLDesc.set && innerHTMLDesc.configurable) {
    Object.defineProperty(ElementProto, 'innerHTML', {
      configurable: true,
      enumerable: innerHTMLDesc.enumerable,
      get: innerHTMLDesc.get,
      set(value) {
        if (isHTMLStyleElement(this) && value != null) {
          const nextCSS = rebaseCSSValue(String(value));
          return innerHTMLDesc.set.call(this, nextCSS !== null ? nextCSS : value);
        }
        const next = isRewritableHTMLContext(this) && value != null ? rebaseHTMLFragment(String(value)) : null;
        return innerHTMLDesc.set.call(this, next !== null ? next : value);
      },
    });
  }
  const outerHTMLDesc = ElementProto && Object.getOwnPropertyDescriptor(ElementProto, 'outerHTML');
  if (ElementProto && outerHTMLDesc && outerHTMLDesc.set && outerHTMLDesc.configurable) {
    Object.defineProperty(ElementProto, 'outerHTML', {
      configurable: true,
      enumerable: outerHTMLDesc.enumerable,
      get: outerHTMLDesc.get,
      set(value) {
        const next = isRewritableOuterHTMLContext(this) && value != null ? rebaseHTMLFragment(String(value)) : null;
        return outerHTMLDesc.set.call(this, next !== null ? next : value);
      },
    });
  }
  const ShadowRootProto = G.ShadowRoot && G.ShadowRoot.prototype;
  const shadowInnerHTMLDesc = ShadowRootProto && Object.getOwnPropertyDescriptor(ShadowRootProto, 'innerHTML');
  if (ShadowRootProto && shadowInnerHTMLDesc && shadowInnerHTMLDesc.set && shadowInnerHTMLDesc.configurable) {
    Object.defineProperty(ShadowRootProto, 'innerHTML', {
      configurable: true,
      enumerable: shadowInnerHTMLDesc.enumerable,
      get: shadowInnerHTMLDesc.get,
      set(value) {
        const next = value != null ? rebaseHTMLFragment(String(value)) : null;
        return shadowInnerHTMLDesc.set.call(this, next !== null ? next : value);
      },
    });
  }
  if (ElementProto && typeof ElementProto.insertAdjacentHTML === 'function') {
    const nativeInsertAdjacentHTML = ElementProto.insertAdjacentHTML;
    ElementProto.insertAdjacentHTML = function(position, htmlStr) {
      const pos = String(position).toLowerCase();
      const canRewrite = pos === 'beforebegin' || pos === 'afterend'
        ? isRewritableOuterHTMLContext(this)
        : isRewritableHTMLContext(this);
      const next = canRewrite && htmlStr != null ? rebaseHTMLFragment(String(htmlStr)) : null;
      return nativeInsertAdjacentHTML.call(this, position, next !== null ? next : htmlStr);
    };
  }
  const NodeProto = G.Node && G.Node.prototype;
  const textContentDesc = NodeProto && Object.getOwnPropertyDescriptor(NodeProto, 'textContent');
  if (NodeProto && textContentDesc && textContentDesc.set && textContentDesc.configurable) {
    Object.defineProperty(NodeProto, 'textContent', {
      configurable: true,
      enumerable: textContentDesc.enumerable,
      get: textContentDesc.get,
      set(value) {
        if (isHTMLStyleElement(this) && value != null) {
          const nextCSS = rebaseCSSValue(String(value));
          return textContentDesc.set.call(this, nextCSS || value);
        }
        return textContentDesc.set.call(this, value);
      },
    });
  }

  function rebaseAnchorHref(anchor) {
    if (!anchor || typeof anchor.getAttribute !== 'function') return;
    const raw = anchor.getAttribute('href');
    if (raw != null) {
      const next = rebaseURL(raw);
      if (next && typeof anchor.setAttribute === 'function') anchor.setAttribute('href', next);
      return;
    }
    if (typeof anchor.getAttributeNS === 'function' && typeof anchor.setAttributeNS === 'function') {
      const xlink = anchor.getAttributeNS('http://www.w3.org/1999/xlink', 'href');
      if (xlink != null) {
        const next = rebaseURL(xlink);
        if (next) anchor.setAttributeNS('http://www.w3.org/1999/xlink', 'xlink:href', next);
      }
    }
  }
  const AnchorProto = G.HTMLAnchorElement && G.HTMLAnchorElement.prototype;
  if (AnchorProto && typeof AnchorProto.click === 'function') {
    const nativeAnchorClick = AnchorProto.click;
    AnchorProto.click = function() {
      if (!this.isConnected) rebaseAnchorHref(this);
      return nativeAnchorClick.apply(this, arguments);
    };
  }
  const clickHost = typeof G.addEventListener === 'function'
    ? G
    : (doc && typeof doc.addEventListener === 'function' ? doc : null);
  if (clickHost) {
    const onAnchorActivate = function(event) {
      if (!event || event.defaultPrevented) return;
      const node = typeof event.composedPath === 'function' ? event.composedPath()[0] : event.target;
      const el = node && node.nodeType === 1 ? node : node && node.parentElement;
      const anchor = el && typeof el.closest === 'function' ? el.closest('a') : null;
      if (anchor) rebaseAnchorHref(anchor);
    };
    for (const eventName of ['click', 'auxclick', 'contextmenu']) {
      clickHost.addEventListener(eventName, onAnchorActivate);
    }
  }
})();