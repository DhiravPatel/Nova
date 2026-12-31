/** /gate/<site>?to=<path>: somebody comes from a protected address and wants to go back there (DOM-08). */
export function gateWish(l: Pick<Location, 'pathname' | 'search'> = location): { site: string; to: string } | null {
  const m = /^\/gate\/([A-Za-z0-9_-]{1,64})\/?$/.exec(l.pathname);
  if (!m) return null;
  const to = new URLSearchParams(l.search).get('to') ?? '/';
  // Only a path of the address itself. The server checks it again.
  return { site: m[1]!, to: /^\/(?![/\\])/.test(to) && to.length <= 4000 ? to : '/' };
}
