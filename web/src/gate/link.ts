import { store } from '@/sdk/store.ts';

/** The secret of the invitation that was opened in this tab (PRM-01). It lives only in memory. */
export const invitation = store('');

/** #/invite/<token>. The address is cleaned at once, so that the link stays neither in the history nor on the screen. */
export function takeInvitation(): void {
  const m = /^#\/invite\/([^/?#]{1,200})\/?$/.exec(location.hash);
  if (!m) return;
  history.replaceState(null, '', location.pathname + location.search);
  try {
    invitation.set(decodeURIComponent(m[1]!));
  } catch {
    // A damaged link is no secret and still leads to the page that says so.
    invitation.set(m[1]!);
  }
}
takeInvitation();
// A link can also be opened in a tab that already shows NOVA.
addEventListener('hashchange', takeInvitation);
