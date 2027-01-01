import { useState } from 'react';
import type { Hello } from '@/sdk/live.ts';
import { CodeBlock } from '@/ui';
import { Claim, Owned } from './claim.tsx';
import { Frame } from './frame.tsx';
import { SignIn } from './signin.tsx';
import { useGate } from './texts.ts';

/**
 * The pages before the desktop.
 *
 * - `reason` 'signIn': nobody is signed in. 'claim': the server has no owner.
 *   'expired': the desktop waits behind this page with all typed text.
 * - After the server has set the session cookie, `await onSignedIn()` (the same
 *   as `completeSignIn()` from '@/sdk') opens or continues the desktop.
 */
export interface GateProps {
  hello: Hello;
  reason: 'signIn' | 'claim' | 'expired';
  /** What happened before: on the lock screen (IAM-07-E1, E2) or in an emergency (IAM-17-E2). */
  why?: 'ended' | 'failures' | 'emergency';
  onSignedIn: () => Promise<void>;
}

/** Takes the code out of the address at once, so that it stays neither in the history nor on the screen. */
function takeCode(): string {
  const m = /^#claim=([^&]{1,200})$/.exec(location.hash);
  if (!m) return '';
  history.replaceState(history.state, '', location.pathname + location.search);
  try {
    return decodeURIComponent(m[1]!);
  } catch {
    return '';
  }
}
let fromLink = takeCode();
// A link can also be opened in a tab that already shows NOVA.
addEventListener('hashchange', () => {
  fromLink = takeCode() || fromLink;
});

export default function Gate({ hello, reason, why, onSignedIn }: GateProps) {
  const [code] = useState(() => fromLink);
  const [page, setPage] = useState<'claim' | 'signIn' | 'owned'>(reason === 'claim' ? 'claim' : code && reason === 'signIn' ? (hello.reset ? 'claim' : 'owned') : 'signIn');
  const t = useGate();
  const [note, setNote] = useState<string | undefined>(why && t(why === 'emergency' ? 'outToo' : `lock.${why}`));
  const leave = async () => {
    fromLink = '';
    await onSignedIn();
  };
  if (hello.safe === false) return <Unsafe hello={hello} />;
  if (page === 'claim') return <Claim hello={hello} code={code} reset={reason !== 'claim'} onSignedIn={leave} onSignIn={(why) => { setNote(why); setPage('signIn'); }} />;
  if (page === 'owned') return <Owned hello={hello} onSignIn={() => setPage('signIn')} />;
  return <SignIn hello={hello} expired={reason === 'expired'} note={note} noteTone={why === 'failures' || why === 'emergency' ? 'warning' : why && 'info'} onSignedIn={leave} onCode={() => setPage('claim')} />;
}

export function Unsafe({ hello }: { hello: Hello }) {
  const t = useGate();
  return (
    <Frame title={t('unsafe.title')} hello={hello}>
      <p>{t('unsafe.body')}</p>
      <p>{t('unsafe.how')}</p>
      <CodeBlock wrap label={t('unsafe.command')} text={`ssh -N -L 8443:127.0.0.1:8443 -L 8444:127.0.0.1:8444 ${t('unsafe.account')}@${location.hostname}`} />
      <p>{t('unsafe.then', { address: 'http://localhost:8443' })}</p>
    </Frame>
  );
}
