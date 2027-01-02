import { useState } from 'react';
import { useT } from '@/i18n';
import { notify, notifyFault, useAction, useCan, useWindow, useWish, wish } from '@/sdk';
import { Badge, Button, CopyButton, Dialog, Empty, Field, Form, List, Notice, Page, Section, Select, State, Time, View } from '@/ui';
import { memberLink, useSpans } from './Share.tsx';
import type { ShareLook, Shared as S, SharedWith } from './types.ts';

const source = 'previews.shares';
const often = { keep: true, on: 'preview.shared', everyMs: 5_000 };

/** What is shared now: the own previews with their visitors, and those of others for members (PRV-03). */
export function Shared() {
  const share = useCan('previews.share');
  return <Page><div className="flex max-w-4xl flex-col gap-6 p-(--pad)">{share && <Mine />}<WithMe /></div></Page>;
}

function Mine() {
  const t = useT('prv');
  const state = useWish<{ shares: S[] }>(source, {}, often);
  const [more, setMore] = useState<S>();
  return (
    <Section title={t('shared.mine')} description={t('shared.mineWhat')}>
      <View state={state} isEmpty={(d) => d.shares.length === 0} empty={{ title: t('shared.none'), body: t('shared.noneWhat') }}>
        {(d) => <List label={t('shared.mine')} items={d.shares} itemKey={(s) => s.id} render={(s) => <Line s={s} onMore={() => setMore(s)} />} />}
      </View>
      {more && <Extend s={more} onClose={() => setMore(undefined)} />}
    </Section>
  );
}

function Line({ s, onMore }: { s: S; onMore: () => void }) {
  const t = useT('prv');
  const port = String(s.port);
  const end = useAction<{ id: string }>('previews.share.end', { invalidate: source, done: () => t('shared.endedNow', { port }) });
  return (
    <div className="flex flex-col gap-1 py-1">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <span className="font-mono font-semibold">{port}</span>
        {s.ended ? <State tone="neutral">{t('shared.ended')}</State> : s.silent ? <State tone="warning">{t('shared.silent')}</State> : <State tone="success">{t('shared.on')}</State>}
        <span>{t(s.audience === 'link' ? 'share.link' : 'share.members')}</span>
        {s.may === 'look' && <Badge>{t('share.look')}</Badge>}{s.password && <Badge>{t('share.password')}</Badge>}{s.project && <Badge>{s.project.name}</Badge>}
      </div>
      <p className="text-small text-soft">
        {!s.mine && <>{t('shared.by', { name: s.by })} </>}
        {s.ended ? <>{t(`shared.why.${s.why ?? 'hand'}`)} <Time at={s.ended} /></> : <>{t('share.until')} <Time at={s.until} as="dateTime" /></>}
        {' · '}{t('shared.visits', { count: s.visits })}
      </p>
      {!s.ended && <p>{s.now.length + s.guests === 0 ? t('shared.nobody') : t('shared.now', { names: [...s.now, ...(s.guests ? [t('shared.guests', { count: s.guests })] : [])].join(', ') })}</p>}
      {!s.ended && s.turned > 0 && <Notice tone="warning" title={t('shared.turned', { count: s.turned })}>{t('shared.turnedWhat', { count: s.most })}</Notice>}
      {!s.ended && (
        <div className="flex flex-wrap items-center gap-2">
          <Button small busy={end.busy} aria-label={t('shared.endOf', { port })} onClick={() => end.run({ id: s.id })}>{t('shared.end')}</Button>
          <Button small aria-label={t('shared.extendOf', { port })} onClick={onMore}>{t('shared.extend')}</Button>
          {s.audience === 'members' && <CopyButton text={memberLink(s.id)} label={t('shared.copy', { port })} />}
        </div>
      )}
    </div>
  );
}

function Extend({ s, onClose }: { s: S; onClose: () => void }) {
  const t = useT('prv');
  const look = useWish<ShareLook>('previews.share.look', { port: s.port });
  const offer = useSpans()(look.data?.longest ?? 1440);
  const [minutes, setMinutes] = useState('240');
  const port = String(s.port);
  const run = useAction<{ id: string; port: number; minutes: number }>('previews.share.extend', {
    faults: 'inline', invalidate: source, onDone: onClose, done: () => t('shared.extended', { port }),
    ask: () => ({ title: t('shared.askExtend', { port }), body: t('shared.askExtendBody'), verb: t('shared.extend'), keep: t('shared.askExtendKeep') }),
  });
  return (
    <Dialog open onClose={onClose} title={t('shared.extendOf', { port })} size="small">
      <Form submit={t('shared.extend')} busy={run.busy} fault={run.fault} onCancel={onClose} onSubmit={() => run.run({ id: s.id, port: s.port, minutes: Number(minutes) })}>
        <Field label={t('shared.fromNow')}><Select value={offer.some((o) => o.value === minutes) ? minutes : offer.at(-1)!.value} onChange={setMinutes} options={offer} /></Field>
      </Form>
    </Dialog>
  );
}

function WithMe() {
  const t = useT('prv');
  const { params } = useWindow();
  const wanted = String(params.share ?? '');
  const state = useWish<{ shares: SharedWith[] }>('previews.shared', {}, often);
  return (
    <Section title={t('shared.withMe')}>
      <View state={state}>
        {(d) => {
          const shares = [...d.shares].sort((a, b) => Number(b.id === wanted) - Number(a.id === wanted));
          return (
            <div className="flex flex-col gap-3">
              {wanted && !d.shares.some((s) => s.id === wanted) && <Notice title={t('shared.gone')}>{t('shared.goneWhat')}</Notice>}
              {shares.length ? <List label={t('shared.withMe')} items={shares} itemKey={(s) => s.id} render={(s) => <Theirs s={s} first={s.id === wanted} />} /> : <Empty title={t('shared.noneForMe')} />}
            </div>
          );
        }}
      </View>
    </Section>
  );
}

function Theirs({ s, first }: { s: SharedWith; first: boolean }) {
  const t = useT('prv');
  const port = String(s.port);
  const open = async () => {
    // Directly from the click, or the browser refuses the new tab.
    const tab = window.open('about:blank', '_blank');
    if (!tab) return notify({ tone: 'warning', text: t('tab.refused') });
    tab.opener = null;
    try {
      tab.location.replace((await wish<{ address: string }>('previews.share.pass', { id: s.id })).address);
    } catch (e) {
      tab.close();
      notifyFault(e);
    }
  };
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 py-1">
      <div className="min-w-0 flex-1 basis-56">
        <p className="[overflow-wrap:anywhere]">{t('shared.from', { name: s.by, port })}</p>
        <p className="text-small text-soft">{s.may === 'look' && <>{t('share.look')} · </>}{t('share.until')} <Time at={s.until} as="dateTime" /></p>
      </div>
      <Button small variant={first ? 'primary' : undefined} aria-label={t('shared.openOf', { name: s.by, port })} onClick={open}>{t('shared.open')}</Button>
    </div>
  );
}
