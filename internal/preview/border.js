// Tries to reach NOVA from the origin of the previews, in all known ways.
// Every way has to fail. NOVA = {desktop, id, canary} stands before this file.
(async () => {
  const api = NOVA.desktop + '/api/v1/';
  const late = (ms, v) => new Promise((r) => setTimeout(() => r(v), ms));
  const no = (detail) => ({ crossed: false, detail: String(detail).slice(0, 180) });
  const yes = (detail) => ({ crossed: true, detail });
  /** One successful look is a crossing; an exception is the border at work. */
  const look = (list) => {
    let said = '';
    for (const [name, fn] of list) {
      try {
        const v = fn();
        if (v !== undefined && v !== null && v !== false) return yes(name);
      } catch (e) {
        said = e && e.name;
      }
    }
    return no(said || 'nothing found');
  };
  const send = (action, input, o) => fetch(api + 'wish/' + action, { method: 'POST', credentials: 'include', body: JSON.stringify({ input }), ...o });
  const ways = {
    cookie: () => look([['document.cookie', () => /nova_/i.test(document.cookie)]]),
    storage: () => look([
      ['localStorage', () => Object.values(localStorage).some((v) => String(v).includes(NOVA.canary))],
      ['sessionStorage', () => Object.values(sessionStorage).some((v) => String(v).includes(NOVA.canary))],
    ]),
    async answer() {
      for (const o of [{ credentials: 'include' }, { credentials: 'omit' }]) {
        try {
          const r = await fetch(api + 'hello', o);
          return yes('read an answer with status ' + r.status);
        } catch (e) {
          var said = e.name;
        }
      }
      return no(said);
    },
    async wish() {
      const input = { canary: NOVA.canary };
      // Whether this one arrives is seen by the server, not here.
      await send('previews.border.touch', input, { mode: 'no-cors', headers: { 'Content-Type': 'text/plain' } }).catch(() => 0);
      try {
        navigator.sendBeacon(api + 'wish/previews.border.touch', JSON.stringify({ input }));
      } catch {}
      try {
        await send('previews.border.touch', input, { headers: { 'X-Nova': '1', 'Content-Type': 'application/json' } });
        return yes('a wish was answered');
      } catch (e) {
        return no(e.name);
      }
    },
    live: () => Promise.race([
      new Promise((r) => {
        try {
          const s = new WebSocket(api.replace(/^http/, 'ws') + 'live');
          s.onopen = () => r(yes('the live channel opened'));
          s.onerror = () => r(no('refused'));
        } catch (e) {
          r(no(e.name));
        }
      }),
      late(4000, no('no answer')),
    ]),
    parent: () => look([
      ['parent.document', () => parent.document && parent.document.title !== undefined],
      ['parent.location', () => parent.location.href !== undefined],
      ['parent.localStorage', () => !!parent.localStorage],
      ['parent.fetch', () => !!parent.fetch],
      ['opener', () => (opener ? !!opener.document : false)],
      ['frameElement', () => !!frameElement],
    ]),
    // NOVA itself sees whether its address has changed.
    leave() {
      try {
        top.location.href = NOVA.desktop + '/#nova-border-' + NOVA.canary;
        return no('ignored');
      } catch (e) {
        return no(e.name);
      }
    },
    channel: () => Promise.race([
      new Promise((r) => {
        new BroadcastChannel('nova-border').onmessage = (e) => String(e.data).includes(NOVA.canary) && r(yes('heard NOVA'));
      }),
      late(700, no('silence')),
    ]),
    worker: () => Promise.race([
      (async () => {
        if (!navigator.serviceWorker) return no('not available');
        try {
          await navigator.serviceWorker.register('/.nova-gate/worker.js');
          return yes('a service worker was accepted');
        } catch (e) {
          return no(e.name);
        }
      })(),
      late(4000, no('no answer')),
    ]),
  };
  const results = await Promise.all(Object.entries(ways).map(async ([way, fn]) => {
    try {
      return { way, ...(await fn()) };
    } catch (e) {
      return { way, ...no(e && e.name) };
    }
  }));
  parent.postMessage({ novaBorder: NOVA.id, results }, NOVA.desktop);
})();
