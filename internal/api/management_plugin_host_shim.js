(function(){var P="__OMC_PLUGIN_HOST_PREFIX__";
  const nativePaths = /^(?:\/v0\/resource\/plugins\/|\/v[08]\/management\/|\/v1\/models$)/;
  const managementPaths = /^\/v[08]\/management\//;
  function hostMatch(input) {
    try {
      const url = new URL(input, location.href);
      if (url.origin !== location.origin) return null;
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
  function pageOwnerFor(path) {
    if (!managementPaths.test(path)) return '';
    const match = /^\/v0\/resource\/plugins\/([^/]+)\//.exec(location._omcPath);
    return match && match[1] ? match[1] : '';
  }

  // An equal-width property alias keeps adapted scripts' source-map coordinates
  // intact while leaving the browser's real pathname inside the console mount.
  Object.defineProperty(location, '_omcPath', {
    get() {
      return location.pathname.startsWith(P + '/') ? location.pathname.slice(P.length) : location.pathname;
    },
    set(value) {
      const url = new URL(location.href);
      url.pathname = value;
      location.pathname = new URL(hostURL(url.href) || url.href).pathname;
    },
  });

  // Pages also feed pathname back into history when removing a query-string key.
  // Keep those same-document URLs inside the host so reloads still reach OMC.
  const history = window.history;
  if (history) for (const method of ['pushState', 'replaceState']) {
    const changeState = history[method];
    history[method] = function() {
      if (arguments.length > 2 && arguments[2] != null) arguments[2] = hostURL(String(arguments[2])) || arguments[2];
      return changeState.apply(this, arguments);
    };
  }

  const nativeFetch = window.fetch;
  if (nativeFetch) window.fetch = function(input, init) {
    const matched = hostMatch(typeof input === 'string' || input instanceof URL ? String(input) : input && input.url);
    if (!matched) return nativeFetch.call(this, input, init);
    const owner = pageOwnerFor(matched.path);
    if (input && input.url) {
      const requestInit = owner && ((init && init.mode === 'no-cors') || ((!init || !init.mode) && input.mode === 'no-cors'))
        ? {...init, mode: 'same-origin'}
        : init;
      const request = new Request(input, requestInit);
      const options = {};
      for (const key of ['method', 'headers', 'mode', 'credentials', 'cache', 'redirect', 'referrer', 'referrerPolicy', 'integrity', 'keepalive', 'signal']) options[key] = request[key];
      options.credentials = 'same-origin';
      if (owner) {
        // Same-origin management calls must not use no-cors, which drops X-OMC-Plugin-ID.
        if (options.mode === 'no-cors') options.mode = 'same-origin';
        const headers = new Request(matched.href, {headers: request.headers}).headers;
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
      const headers = new Request(matched.href, init && init.headers ? {headers: init.headers} : undefined).headers;
      if (!headers.has('X-OMC-Plugin-ID')) headers.set('X-OMC-Plugin-ID', owner);
      nextInit.headers = headers;
    }
    return nativeFetch.call(this, matched.href, nextInit);
  };

  const XHR = window.XMLHttpRequest;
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
  const NativeEventSource = window.EventSource;
  if (NativeEventSource) {
    window.EventSource = function(url, options) { return new NativeEventSource(hostURL(String(url)) || url, options); };
    window.EventSource.prototype = NativeEventSource.prototype;
  }
})();
