import { store } from '@/sdk/store.ts';

/** The secret of the invitation that was opened in this tab (PRM-01). It lives only in memory. */
export const invitation = store('');
/** The secret of a personal link for NOVA's new address (IAM-16). */
export const moving = store('');

/** #/invite/<token> and #/move/<token>. The address is cleaned at once, so that the link stays neither in the history nor on the screen. */
export function takeInvitation(): void {
  const m = /^#\/(invite|move)\/([^/?#]{1,200})\/?$/.exec(location.hash);
  if (!m) return;
  history.replaceState(null, '', location.pathname + location.search);
  const to = m[1] === 'move' ? moving : invitation;
  try {
    to.set(decodeURIComponent(m[2]!));
  } catch {
    // A damaged link is no secret and still leads to the page that says so.
    to.set(m[2]!);
  }
}
takeInvitation();
// A link can also be opened in a tab that already shows NOVA.
addEventListener('hashchange', takeInvitation);
