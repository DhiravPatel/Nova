import { Radio, UsersRound } from 'lucide-react';
import { useEffect, useState } from 'react';
import { notifyFault } from '@/sdk/action.ts';
import { around, atObject, type HerePerson } from '@/sdk/here.ts';
import { useStore } from '@/sdk/store.ts';
import { useStream } from '@/sdk/streams.ts';
import { canOpenObject, openObject } from '@/sdk/apps.ts';
import { wish } from '@/sdk/wish.ts';
import { Button, Count, Popover, Segmented, State, Tooltip } from '@/ui';
import { openWindow } from './desk.ts';
import { shares, type SharedShell } from './here.ts';
import { useShell } from './texts.ts';

/** Who is here, and how one is seen oneself. Hidden while nobody else can be seen and nothing is shared. */
export function PeopleButton({ className }: { className: string }) {
  const t = useShell();
  const a = useStore(around);
  const shared = useStore(shares).filter((s) => !s.mine);
  if (!a) return null;
  const others = a.people.filter((p) => !p.self);
  const set = (state: HerePerson['state']) => void wish('presence.set', { state }).catch(notifyFault);
  const label = t('here.label', { count: others.length });
  return (
    <Popover align="end" label={t('here.title')} trigger={
      <button type="button" aria-label={label} className={className}><UsersRound size={17} aria-hidden /><Count value={others.length} label="" />{shared.length > 0 && <Radio size={14} aria-hidden className="text-info" />}</button>
    }>
      <p className="mb-2 font-semibold">{t('here.title')}</p>
      {a.off && <p className="mb-2 text-soft">{t('here.off')}</p>}
      {!others.length && <p className="text-soft">{t('here.nobody')}</p>}
      {others.length > 0 && <ul className="flex flex-col gap-2">{others.map((p) => <li key={p.person}><One p={p} /></li>)}</ul>}
      {shared.length > 0 && (
        <div className="mt-3 border-t border-line pt-3">
          <p className="mb-1 font-semibold">{t('here.shared')}</p>
          <ul className="flex flex-col gap-1">{shared.map((s) => <li key={s.id} className="flex items-center gap-2"><span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{t('here.sharedBy', { name: s.owner, title: s.title })}</span><Button small onClick={() => openWindow('together', { tab: 'shells', share: s.id })}>{t('here.join')}</Button></li>)}</ul>
        </div>
      )}
      {!a.off && (
        <div className="mt-3 border-t border-line pt-3">
          <Segmented label={t('here.me')} value={a.mine} onChange={set} options={(['present', 'busy', 'invisible'] as const).map((x) => ({ value: x, label: t(`here.state.${x}`) }))} />
          <p className="mt-2 text-small text-soft">{t('here.meHint')}</p>
        </div>
      )}
    </Popover>
  );
}

function One({ p }: { p: HerePerson }) {
  const t = useShell();
  return (
    <div>
      <p className="flex flex-wrap items-center gap-2"><strong className="font-semibold [overflow-wrap:anywhere]">{p.name}</strong>{p.guest && <State tone="off">{t('here.guest')}</State>}{p.state === 'busy' && <State tone="busy">{t('here.state.busy')}</State>}</p>
      {p.changing.map((o) => <p key={`c${o.kind}${o.id}`} className="text-small text-warning">{t('here.changes', { name: o.name })}</p>)}
      {p.open.length > 0 && <p className="text-small text-soft">{t('here.open')} {p.open.slice(0, 8).map((o, i) => <span key={`${o.kind}${o.id}`}>{i > 0 && ', '}{canOpenObject(o) ? <button type="button" className="underline [overflow-wrap:anywhere]" onClick={() => openObject(o)}>{o.name}</button> : o.name}</span>)}</p>}
    </div>
  );
}

/** In a question before something risky: who else has the same thing open. It compares the names, and says which thing it is. */
export function AlsoHere({ name }: { name: string }) {
  const t = useShell();
  const a = useStore(around);
  const who = atObject(a, (o) => o.name === name);
  if (!who.length) return null;
  return <p role="status" className="mb-4 flex gap-2 rounded-md border border-line p-2"><UsersRound size={17} aria-hidden className="mt-0.5 shrink-0 text-warning" /><span>{t('here.also', { names: who.map((p) => p.name).join(', '), count: who.length, name })}</span></p>;
}

/** Stands on every page as long as others can see a shell of this person, with its end. While it stands there, the others may type. */
export function SharingBanner() {
  return <>{useStore(shares).filter((s) => s.mine).map((s) => <Sharing key={s.id} first={s} />)}</>;
}

function Sharing({ first }: { first: SharedShell }) {
  const t = useShell();
  const [now, setNow] = useState(first);
  const live = useStream<SharedShell>('share.watch', { id: first.id }, setNow, { whenHidden: 'keep' });
  const over = !!now.ended || live.fault?.code === 'NOT-FOUND';
  useEffect(() => { if (over) shares.set((l) => l.filter((s) => s.id !== first.id)); }, [over, first.id]);
  const here = now.people.filter((p) => p.here && p.may !== 'own');
  const typing = now.people.filter((p) => p.typing && p.may !== 'own').map((p) => p.name);
  return (
    <div role="status" className="relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <Radio size={17} aria-hidden className="text-warning" />
      <p className="min-w-0 flex-1 [overflow-wrap:anywhere]"><strong className="font-semibold">{t('here.youShare', { title: now.title })}</strong> {typing.length ? t('here.types', { names: typing.join(', ') }) : here.length ? t('here.see', { names: here.map((p) => p.name).join(', ') }) : t('here.waits')}</p>
      <Button small onClick={() => openWindow('together', { tab: 'shells' })}>{t('here.people')}</Button>
      <Tooltip text={t('here.endHint')}><Button small variant="danger" onClick={() => void wish('share.end', { id: first.id }).then(() => shares.set((l) => l.filter((s) => s.id !== first.id)), notifyFault)}>{t('here.end')}</Button></Tooltip>
    </div>
  );
}
