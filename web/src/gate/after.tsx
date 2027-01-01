import { useState } from 'react';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { format } from '@/sdk/format.ts';
import type { Hello } from '@/sdk/live.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, FaultNotice, Notice } from '@/ui';
import { Frame } from './frame.tsx';
import { useGate } from './texts.ts';

export interface News { id: string; device: string; ip: string; mode: string; at: string }
export interface AskMove { host: string; passkeys: boolean }

/**
 * Between the sign-in and the desktop: sign-ins on new devices that nobody has
 * answered (IAM-15), and the question to register at the new address (IAM-16).
 */
export function After({ hello, news: first, move, onDone }: { hello: Hello; news: News[]; move?: AskMove; onDone: () => Promise<void> }) {
  const t = useGate();
  const [news, setNews] = useState(first);
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const go = async (hash = '') => {
    setBusy(true);
    // The desktop opens what stands in the address.
    if (hash) location.hash = hash;
    try {
      await onDone();
    } catch (e) {
      setFault(toFault(e));
      setBusy(false);
    }
  };
  const mine = async (n: News) => {
    setBusy(true);
    setFault(null);
    try {
      await wish('iam.devices.mine', { id: n.id }, { interactive: false });
      const left = news.filter((x) => x !== n);
      setNews(left);
      if (!left.length && !move) return await go();
    } catch (e) {
      setFault(toFault(e));
    }
    setBusy(false);
  };
  const n = news[0];
  if (n) {
    return (
      <Frame title={t('news.title')} hello={hello}>
        <p>{t('news.body')}</p>
        <Notice title={n.device}>{t('news.where', { place: n.mode === 'tunnel' ? t('tunnel') : n.ip, time: format.dateTime(n.at) })}</Notice>
        {fault && <FaultNotice fault={fault} />}
        <div className="flex flex-wrap gap-2">
          <Button variant="primary" busy={busy} onClick={() => void mine(n)}>{t('news.mine')}</Button>
          <Button variant="danger" busy={busy} onClick={() => void go('#/account?tab=devices')}>{t('news.other')}</Button>
          <Button variant="quiet" busy={busy} onClick={() => void go()}>{t('news.later')}</Button>
        </div>
      </Frame>
    );
  }
  return (
    <Frame title={t('move.askTitle', { host: move?.host ?? '' })} hello={hello}>
      <p>{t(move?.passkeys ? 'move.ask' : 'move.askNumber')}</p>
      {fault && <FaultNotice fault={fault} />}
      <div className="flex flex-wrap gap-2">
        <Button variant="primary" busy={busy} onClick={() => void go('#/account?tab=methods')}>{t('move.now')}</Button>
        <Button variant="quiet" busy={busy} onClick={() => void go()}>{t('news.later')}</Button>
      </div>
    </Frame>
  );
}
