import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, openObject, useAction, useCan, useWindow, useWish, type Params } from '@/sdk';
import { Button, Disclosure, List, Notice, Page, Section, Time, View } from '@/ui';
import { AsideDialog, AsideLine, facts, Grade, useRun, word } from './shared.tsx';
import type { Blocks, Brief, PastScore, Point, Score as S } from './types.ts';

const get = 'security.score.get';
const back = 'security.score.aside-off';

/** Parts of the list that another application solves. */
const elsewhere: Record<string, [app: string, params?: Params]> = {
  packages: ['packages', { tab: 'updates' }], people: ['people'], git: ['projects'], backups: ['backups'], runtimes: ['projects', { runtimes: true }], containers: ['containers', { view: 'guard' }], nova: ['updates'],
};

/** What is open on this server, the worst first, with the next step (SEC-01). */
export function Score() {
  const t = useT('sec');
  const may = useCan('security.harden');
  const state = useWish<S>(get, {}, { on: ['security.score-changed', 'setting.changed'], keep: true, everyMs: 60_000 });
  const check = useRun<Record<string, never>>('security.score.check', 'security.score', state.retry);
  const [aside, setAside] = useState<Point | null>(null);
  const open = (l: Point[]) => <Points points={l} onAside={may ? setAside : undefined} />;
  return (
    <Page>
      <View state={state} isEmpty={(s) => !s.at && !check.busy} empty={{ title: t('score.first'), body: t('score.firstWhat'), action: { label: t('score.check'), run: () => void check.run({}) } }}>
        {(s) => (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <div className="flex flex-wrap items-start justify-between gap-4">
              <div className="min-w-0 flex-1 basis-64">
                {s.score === undefined
                  ? <p className="text-title">{s.at ? t('score.none') : t('score.first')}</p>
                  : <p className="text-title"><span className="text-[2.5rem] leading-none font-semibold tabular-nums">{s.score}</span> {t('score.of')}</p>}
                <p>{s.open.length === 0 && s.at && !s.problem ? t('score.clean') : t('score.open', { count: s.open.length })}</p>
                <p className="text-small text-soft">{t('score.notSafe')}</p>
                {s.at && <p className="text-small text-soft">{t('score.checked')} <Time at={s.at} /></p>}
              </div>
              <Button busy={check.busy} onClick={() => check.run({})}>{t('score.check')}</Button>
            </div>
            {check.view}
            {s.problem && (
              <Notice tone="warning" title={s.problem.message}>
                <p>{t('score.incomplete')}</p>
                <ul className="list-disc pl-5">{s.missing.map((m) => <li key={m.name}>{word(t, 'check', m.name)}{m.why && `: ${m.why}`}</li>)}</ul>
              </Notice>
            )}
            {s.open.length > 0 && <Section title={t('score.top')} description={t('score.topWhat')}>{open(s.open.slice(0, 5))}</Section>}
            {s.open.length > 5 && <Disclosure title={t('score.more', { count: s.open.length - 5 })}>{open(s.open.slice(5))}</Disclosure>}
            <Tries />
            <Section title={t('score.level')} description={t(`level.${s.level}.what`)} actions={may && <Button onClick={() => openApp('settings', { group: 'server.SEC' })}>{t('score.levelChange')}</Button>}>
              <p>{t(`level.${s.level}.name`)} <span className="text-soft">{s.own ? t('score.levelOwn') : t('score.levelAuto')}</span></p>
            </Section>
            <div className="flex flex-col gap-2">
              {s.aside.length > 0 && <Disclosure title={t('score.aside', { count: s.aside.length })}><Points points={s.aside} onBack={may} /></Disclosure>}
              {s.lower.length > 0 && <Disclosure title={t('score.lower', { count: s.lower.length })}><p className="mb-2 text-small text-soft">{t('score.lowerWhat')}</p><Points points={s.lower} /></Disclosure>}
              {s.fine.length > 0 && <Disclosure title={t('score.fine', { count: s.fine.length, all: s.checks })}><ul className="list-disc pl-5">{s.fine.map((n) => <li key={n}>{word(t, 'check', n)}</li>)}</ul></Disclosure>}
              {s.past.length > 1 && <Disclosure title={t('score.past')}><Past past={s.past} /></Disclosure>}
            </div>
            {aside && <AsideDialog action="security.score.aside" back={back} id={aside.key} name={title(t, aside.check, aside.object.name, aside.data)} invalidate={[get]} title={t('score.asideTitle')} what={t('score.asideWhat')} onClose={() => setAside(null)} />}
          </div>
        )}
      </View>
    </Page>
  );
}

const title = (t: ReturnType<typeof useT>, check: string, name: string, data: Point['data']) => (t.has(`point.${check}.title`) ? t(`point.${check}.title`, facts(t, name, data)) : `${name} (${check})`);

/** Explanation, severity and next step of each point (SEC-R2). */
function Points({ points, onAside, onBack }: { points: Point[]; onAside?: (p: Point) => void; onBack?: boolean }) {
  const t = useT('sec');
  const { setParams } = useWindow();
  const again = useAction<{ key: string; until: string; reason: string }>(back, { invalidate: [get], done: () => t('aside.ended') });
  const go = (p: Point) => {
    const other = elsewhere[p.section];
    if (!other) setParams({ section: p.section, ...(p.check === 'door-open' ? { port: p.data.port, proto: p.object.id.split('/')[1] ?? 'tcp' } : {}) });
    else if (p.section !== 'people' || !openObject(p.object)) openApp(other[0], p.object.kind === 'project' && other[0] === 'projects' ? { project: p.object.id.split(':')[0] } : other[1]);
  };
  return (
    <List label={t('score.points')} items={points} itemKey={(p) => p.key} render={(p) => {
      const v = facts(t, p.object.name, p.data), name = title(t, p.check, p.object.name, p.data);
      return (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
            <h3 className="min-w-0 flex-1 basis-56 font-semibold [overflow-wrap:anywhere]">{name}</h3>
            <Grade severity={p.severity} />
          </div>
          {t.has(`point.${p.check}.why`) && <p className="[overflow-wrap:anywhere]">{t(`point.${p.check}.why`, v)}</p>}
          <p className="[overflow-wrap:anywhere]"><span className="font-semibold">{t('score.next')}</span> {t.has(`point.${p.check}.next`) ? t(`point.${p.check}.next`, v) : t('score.nextLook')}</p>
          {p.old && <p className="text-small text-warning">{t('score.old')}</p>}
          {p.aside && <AsideLine aside={p.aside} />}
          <div className="flex flex-wrap gap-2 pt-1">
            <Button small aria-label={t('score.goOf', { name })} onClick={() => go(p)}>{t('score.go')}</Button>
            {onAside && <Button small variant="quiet" aria-label={t('score.asideOf', { name })} onClick={() => onAside(p)}>{t('score.asideGo')}</Button>}
            {onBack && <Button small busy={again.busy} aria-label={t('aside.endOf', { name })} onClick={() => again.run({ key: p.key, until: '', reason: '' })}>{t('aside.end')}</Button>}
          </div>
        </div>
      );
    }} />
  );
}

/** Who tries to get in. Who came in is a page of its own, because looking at it is recorded. */
function Tries() {
  const t = useT('sec');
  const { setParams } = useWindow();
  const b = useWish<Blocks>('security.blocks.list', {}, { keep: true }).data;
  return (
    <Section title={t('score.tries')} actions={<><Button onClick={() => setParams({ section: 'signins' })}>{t('score.toSignins')}</Button><Button onClick={() => setParams({ section: 'blocks' })}>{t('score.toBlocks')}</Button></>}>
      {b && <p>{b.failures ? t('block.recent', { failures: b.failures, networks: b.networks }) : t('block.quiet')} {b.total > 0 && t('score.blocked', { count: b.total })}</p>}
    </Section>
  );
}

function Past({ past }: { past: PastScore[] }) {
  const t = useT('sec');
  const names = (l: Brief[]) => l.map((b) => title(t, b.check, b.name, b.data)).join(' ');
  return (
    <List label={t('score.past')} items={past} itemKey={(p) => p.at} render={(p) => {
      const before = past[past.indexOf(p) + 1];
      return (
        <div>
          <span className="font-semibold tabular-nums">{before ? t('score.change', { from: before.score, to: p.score }) : p.score}</span> <Time at={p.at} />{!p.complete && ` ${t('score.partly')}`}
          {p.why.level && <p className="text-small text-soft">{t('score.whyLevel', { level: t(`level.${p.level}.name`) })}</p>}
          {p.why.aside && <p className="text-small text-soft">{t('score.whyAside')}</p>}
          {p.why.new.length > 0 && <p className="text-small [overflow-wrap:anywhere]">{t('score.whyNew')} {names(p.why.new)}</p>}
          {p.why.solved.length > 0 && <p className="text-small text-soft [overflow-wrap:anywhere]">{t('score.whySolved')} {names(p.why.solved)}</p>}
        </div>
      );
    }} />
  );
}
