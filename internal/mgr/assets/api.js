// Shared CloudNet management API client. Every mgr user API is a POST with a
// JSON envelope {request_id, time, data}; responses use
// {code, msg, request_id, time, data}.
(function () {
  'use strict';

  function mgrRequestID() {
    if (window.crypto && typeof window.crypto.randomUUID === 'function') {
      return window.crypto.randomUUID().replace(/-/g, '');
    }
    var bytes = new Uint8Array(16);
    if (window.crypto && typeof window.crypto.getRandomValues === 'function') {
      window.crypto.getRandomValues(bytes);
    } else {
      for (var i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
    }
    var out = '';
    for (var j = 0; j < bytes.length; j++) out += ('0' + bytes[j].toString(16)).slice(-2);
    return out;
  }

  // mgrAPI(path, data, opts) sends one envelope request to
  // /cloudnet/mgr/api/v1/<path> and resolves with the response `data`.
  // A non-zero envelope code throws Error(msg). On 401 the browser is sent to
  // the new login page (unless opts.quiet401 is set, which is useful for
  // probes such as checking an existing session).
  async function mgrAPI(path, data, opts) {
    var options = opts || {};
    var envelope = {
      request_id: mgrRequestID(),
      time: Date.now(),
      data: data == null ? {} : data
    };
    var init = {
      method: 'POST',
      credentials: 'same-origin',
      cache: 'no-store',
      headers: Object.assign({'Content-Type': 'application/json'}, options.headers || {}),
      body: JSON.stringify(envelope)
    };
    if (options.signal) init.signal = options.signal;
    var url = '/cloudnet/mgr/api/v1/' + String(path).replace(/^\/+/, '');
    var resp = await fetch(url, init);
    var body = null;
    var text = '';
    try { text = await resp.text(); body = text ? JSON.parse(text) : null; } catch (e) { body = null; }
    if (resp.status === 401) {
      if (!options.quiet401) {
        var back = location.pathname + location.search;
        location.replace('/cloudnet/mgr/login?next=' + encodeURIComponent(back));
      }
      throw new Error((body && body.msg) || 'authentication required');
    }
    if (!body || typeof body !== 'object' || typeof body.code !== 'number') {
      throw new Error('invalid response (HTTP ' + resp.status + ')');
    }
    if (body.code !== 0 || !resp.ok) {
      throw new Error(body.msg || ('request failed (HTTP ' + resp.status + ')'));
    }
    return body.data == null ? {} : body.data;
  }

  window.mgrAPI = mgrAPI;
})();
