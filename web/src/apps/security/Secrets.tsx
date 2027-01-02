import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, openObject, useAction, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Disclosure, List, Notice, Page, Section, State, Time, View } from '@/ui';
import { AsideDialog, AsideLine, useRun, word } from './shared.tsx';
import type { Find, Finds, Search } from './types.ts';

const get = 'security.secrets.get';
const all = [get, 'security.score.get'];
const places = ['projects', 'web', 'home', 'settings'];

/** Secrets that others can read (SEC-10). A value is never shown, because NOVA does not keep it. */
export function Secrets() {
  const t = useT('sec');
  const state = useWish<Finds>(get, {}, { on: 'secret.exposed', keep: true });
  const scan = useRun<{ where: string[] }>('security.secrets.scan', 'security.secrets', state.retry);
  const [where, setWhere] = useState(['projects', 'web']);
  const [harmless, setHarmless] = useState<Find | null>(null);
  return (
    <Page>
      <View state={state}>
        {(s) => {
          const rest = s.finds.filter((f) => !f.harmless);
          const now = rest.filter((f) => f.state === 'open' || f.still), closed = rest.filter((f) => f.state === 'closed' && !f.still), marked = s.finds.filter((f) => f.harmless);
          const show = (id: string, l: Find[]) => <List label={t(`find.${id}`)} items={l} itemKey={(f) => `${f.id} ${f.account}`} render={(f) => <Line f={f} onHarmless={() => setHarmless(f)} />} />;
          return (
            <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
              <p className="text-read">{t('find.what')}</p>
              {s.problem && <Notice tone="danger" title={s.problem.message}>{s.problem.next ?? t('find.change')}</Notice>}
              <Section title={t('find.where')} actions={<Button variant="primary" busy={scan.busy} disabledReason={where.length ? undefined : t('find.whereNeeded')} onClick={() => scan.run({ where })}>{t('find.go')}</Button>}>
                <div className="flex flex-col">
                  {places.map((p) => <Checkbox key={p} label={t(`find.place.${p}`)} hint={t.has(`find.placeWhat.${p}`) ? t(`find.placeWhat.${p}`) : undefined} checked={where.includes(p)} onChange={(on) => setWhere((l) => (on ? [...l, p] : l.filter((x) => x !== p)))} />)}
                </div>
                {scan.view}
              </Section>
              <Section title={t('find.open')} description={t('find.openWhat')}>
                {now.length ? show('open', now) : s.last || s.weekly ? <State tone="success">{t('find.none')}</State> : <p className="text-soft">{t('find.first')}</p>}
              </Section>
              {closed.length > 0 && <Section title={t('find.closed')} description={t('find.closedWhat')}>{show('closed', closed)}</Section>}
              {marked.length > 0 && <Disclosure title={t('find.marked', { count: marked.length })}>{show('markedName', marked)}</Disclosure>}
              <Section title={t('find.searches')}>
                {!s.last && !s.weekly && <p className="text-soft">{t('find.never')}</p>}
                {s.last && <Searched s={s.last} />}{s.weekly && <Searched s={s.weekly} weekly />}
              </Section>
              {harmless && <AsideDialog action="security.secrets.harmless" back="security.secrets.harmless-off" id={harmless.id} name={harmless.path} invalidate={all} title={t('find.harmlessTitle')} what={t('find.harmlessWhat')} onClose={() => setHarmless(null)} />}
            </div>
          );
        }}
      </View>
    </Page>
  );
}

function Searched({ s, weekly }: { s: Search; weekly?: boolean }) {
  const t = useT('sec');
  return (
    <div className="border-b border-line py-2 last:border-0">
      <p>{weekly ? t('find.weekly') : t('find.by', { name: s.by })} <Time at={s.at} /></p>
      <p className="text-small text-soft">
        {t('find.files', { files: format.number(s.files), where: s.where.map((w) => word(t, 'find.place', w)).join(', ') })}
        {s.unread > 0 && ` ${t('find.unread', { count: s.unread })}`}{s.large > 0 && ` ${t('find.large', { count: s.large })}`}{s.cut && ` ${t('find.cut')}`}
      </p>
    </div>
  );
}

function Line({ f, onHarmless }: { f: Find; onHarmless: () => void }) {
  const t = useT('sec');
  const close = useAction<{ id: string }, Find>('security.secrets.close', { invalidate: all, done: (x) => t(x.still ? 'find.stillDone' : 'find.closedDone'), undo: () => ({ action: 'security.secrets.back', input: { id: f.id } }) });
  const open = useAction<{ id: string }>('security.secrets.back', {
    invalidate: all, done: () => t('find.backDone'), ask: () => ({ title: t('find.backAsk'), body: t(f.who === 'internet' ? 'find.backPublic' : 'find.backWhat'), verb: t('find.back'), keep: t('find.backKeep') }),
  });
  const block = useAction<{ id: string }, Find>('security.secrets.block', { invalidate: all, done: (x) => t('find.blockDone', { name: x.blocked ?? '' }), undo: () => ({ action: 'security.secrets.unblock', input: { id: f.id } }) });
  const unblock = useAction<{ id: string }>('security.secrets.unblock', { invalidate: all, done: () => t('find.unblockDone'), undo: () => ({ action: 'security.secrets.block', input: { id: f.id } }) });
  const again = useAction<{ key: string; until: string; reason: string }>('security.secrets.harmless-off', { invalidate: all, done: () => t('aside.ended') });
  const world = f.who === 'internet';
  const folder = f.path.slice(0, f.path.lastIndexOf('/')) || '/';
  return (
    <div className="flex flex-col gap-1">
      <div className="flex flex-wrap items-center gap-2">
        <span className="font-mono font-semibold [overflow-wrap:anywhere]">{f.path}</span>
        {f.project && <Badge>{f.project.name}</Badge>}
        {f.example && <Badge>{t('find.example')}</Badge>}
      </div>
      <p>{f.kinds.map((k) => word(t, 'kind', k)).join(', ')}{f.line > 0 && ` ${t('find.line', { line: String(f.line) })}`}</p>
      <State tone={world || f.who === 'web' ? 'danger' : 'warning'}>{t(`find.who.${f.who}`, { group: f.group })}</State>
      {f.url && <p className="text-small text-soft [overflow-wrap:anywhere]">{t(f.asked ? 'find.urlAsked' : 'find.url', { url: f.url })}</p>}
      {f.state === 'closed' && <p className="text-small text-soft">{t(f.byNova ? 'find.byNova' : 'find.byHand')} <Time at={f.closedAt} as="dateTime" /></p>}
      {f.blocked && <p>{t('find.blocked', { name: f.blocked })}</p>}
      {f.still && !f.blocked && <Notice tone="danger" title={t('find.still')}>{t('find.stillWhat')}</Notice>}
      {(world || f.who === 'web') && !f.harmless && <p><span className="font-semibold">{t('score.next')}</span> {t('find.change')}</p>}
      <p className="text-small text-soft">{t('find.seen')} <Time at={f.first} as="date" /></p>
      {f.harmless && <AsideLine aside={f.harmless} />}
      <div className="flex flex-wrap gap-2 pt-1">
        {f.state === 'open' && f.mine && !f.other && !f.harmless && <Button small busy={close.busy} aria-label={t('find.closeOf', { path: f.path })} onClick={() => close.run({ id: f.id })}>{t('find.close')}</Button>}
        {world && f.blocks && !f.blocked && !f.harmless && (f.state === 'open' || f.still) && <Button small busy={block.busy} aria-label={t('find.blockOf', { path: f.path })} onClick={() => block.run({ id: f.id })}>{t('find.block')}</Button>}
        {f.blocked && f.blocks && <Button small variant="quiet" busy={unblock.busy} aria-label={t('find.unblockOf', { path: f.path })} onClick={() => unblock.run({ id: f.id })}>{t('find.unblock')}</Button>}
        {f.state === 'closed' && f.mine && <Button small variant="quiet" busy={open.busy} aria-label={t('find.backOf', { path: f.path })} onClick={() => open.run({ id: f.id })}>{t('find.back')}</Button>}
        {f.project && <Button small aria-label={t('find.secretsOf', { name: f.project.name })} onClick={() => openApp('secrets', { project: f.project!.id }) || openObject(f.project!)}>{t('find.secrets')}</Button>}
        {f.mine && <Button small variant="quiet" aria-label={t('find.folderOf', { path: f.path })} onClick={() => openApp('files', { path: folder })}>{t('find.folder')}</Button>}
        {f.harmless
          ? <Button small busy={again.busy} aria-label={t('aside.endOf', { name: f.path })} onClick={() => again.run({ key: f.id, until: '', reason: '' })}>{t('aside.end')}</Button>
          : <Button small variant="quiet" aria-label={t('find.harmlessOf', { path: f.path })} onClick={onHarmless}>{t('find.harmless')}</Button>}
      </div>
    </div>
  );
}
