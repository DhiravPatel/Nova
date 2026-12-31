import { useCallback, useEffect, useRef, useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import type { Hello } from '@/sdk/live.ts';
import { signOut } from '@/sdk/session.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, FaultNotice, Notice } from '@/ui';
import { Frame } from './frame.tsx';
import { useGate } from './texts.ts';

const TRIES = 3;
/** False if this browser was sent there several times within a minute: it does not keep the pass, and would go round in circles. */
function mayGo(site: string): boolean {
  const key = `nova.gate.${site}`;
  try {
    const times = (JSON.parse(sessionStorage.getItem(key) ?? '[]') as number[]).filter((t) => Date.now() - t < 60_000);
    if (times.length >= TRIES) {
      sessionStorage.removeItem(key);
      return false;
    }
    sessionStorage.setItem(key, JSON.stringify([...times, Date.now()]));
  } catch {
    // Without storage there is no count.
  }
  return true;
}

/** Stands in the place of the desktop: asks for a pass and leaves, or says why not. */
export default function Pass({ hello, site, to, leave = (url) => location.replace(url) }: { hello: Hello; site: string; to: string; leave?: (url: string) => void }) {
  const t = useGate();
  const [fault, setFault] = useState<Fault | null>(null);
  const [circle, setCircle] = useState(false);
  const go = useCallback(async () => {
    setFault(null);
    setCircle(false);
    if (!mayGo(site)) return setCircle(true);
    try {
      const { url } = await wish<{ url: string }>('domains.gate.pass', { site, to }, { interactive: false });
      if (!/^https?:$/.test(new URL(url).protocol)) throw new Error('strange address');
      leave(url);
    } catch (e) {
      setFault(toFault(e));
    }
  }, [site, to, leave]);
  // A pass works once, so it is asked for once.
  const begun = useRef(false);
  useEffect(() => {
    if (begun.current) return;
    begun.current = true;
    void go();
  }, [go]);
  const refused = fault && (fault.status === 403 || fault.status === 404 || fault.code === 'NO-PERMISSION' || fault.code === 'NOT-FOUND');
  return (
    <Frame title={t(refused ? 'pass.refused' : 'pass.title')} hello={hello}>
      {!fault && !circle && <p role="status">{t('pass.going')}</p>}
      {circle && <Notice tone="warning" title={t('pass.circle')}>{t('pass.circleBody')}</Notice>}
      {refused && <p role="alert">{t('pass.refusedBody')}</p>}
      {fault && !refused && <FaultNotice fault={fault} />}
      {(fault || circle) && (
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" onClick={() => void go()}>{t('pass.again')}</Button>
          {refused && <Button onClick={() => void signOut()}>{t('pass.other')}</Button>}
          <Button variant="quiet" onClick={() => location.assign('/')}>{t('pass.nova')}</Button>
        </div>
      )}
    </Frame>
  );
}
