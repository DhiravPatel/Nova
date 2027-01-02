import { useState } from 'react';
import { useT } from '@/i18n';
import { openApp, openObject, useAction, useCan, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, Dialog, Disclosure, Form, List, Notice, Page, SearchInput, Section, State, Switch, Time, View } from '@/ui';
import { AsideDialog, AsideLine, Grade, useRun, word } from './shared.tsx';
import type { Weak, WeakEntry, WeakSettings } from './types.ts';

const get = 'security.weak.get';
const back = 'security.weak.aside-off';
const shown = 100;

/** Which known weakness matters today (SEC-08). */
export function Weaknesses() {
  const t = useT('sec');
  const { params, setParams } = useWindow();
  const state = useWish<Weak>(get, {}, { on: ['weakness.urgent', 'package.*', 'update.finished'], keep: true, everyMs: 120_000 });
  const check = useRun<Record<string, never>>('security.weak.check', 'security.weak', state.retry);
  const [settings, setSettings] = useState(false);
  const [aside, setAside] = useState<WeakEntry | null>(null);
  const find = typeof params.find === 'string' ? params.find : '';
  return (
    <Page>
      <View state={state} isEmpty={(w) => !w.at && !check.busy} empty={{ title: t('weak.first'), body: t('weak.firstWhat'), action: { label: t('weak.check'), run: () => void check.run({}) }, more: { label: t('weak.settings'), run: () => setSettings(true) } }}>
        {(w) => {
          const q = find.toLowerCase();
          const l = w.entries.filter((e) => !q || e.key === find || [e.name, e.project?.name ?? '', ...e.holes, ...e.packages].some((x) => x.toLowerCase().includes(q)));
          const part = (u: WeakEntry['urgency']) => l.filter((e) => !e.aside && e.urgency === u);
          const off = l.filter((e) => e.aside), later = part('later');
          const show = (id: string, entries: WeakEntry[]) => <Entries label={t(`weak.${id}`)} entries={entries} onAside={setAside} />;
          return (
            <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
              <div className="flex flex-wrap items-start justify-between gap-4">
                <p className="min-w-0 flex-1 basis-64 text-read">{t('weak.what')}</p>
                <div className="flex flex-wrap gap-2"><Button onClick={() => setSettings(true)}>{t('weak.settings')}</Button><Button busy={check.busy} onClick={() => check.run({})}>{t('weak.check')}</Button></div>
              </div>
              {check.view}
              {w.problem && <Notice tone="warning" title={w.problem.message}>{t('weak.oldWhat')} <Time at={String(w.problem.data?.at ?? w.dataAt)} as="date" /></Notice>}
              {w.trouble && <Notice tone="warning" title={t('weak.trouble')}>{w.trouble}</Notice>}
              {!w.settings.outside
                ? <Notice tone="info" title={t('weak.inside')} action={{ label: t('weak.settings'), run: () => setSettings(true) }}>{t('weak.insideWhat')}</Notice>
                : !w.supported && <Notice tone="info" title={t('weak.unsupported')}>{t('weak.unsupportedWhat')}</Notice>}
              {w.left > 0 && <Notice tone="info" title={t('weak.left', { count: w.left })}>{t('weak.leftWhat')}</Notice>}
              {(w.entries.length > 10 || find) && <SearchInput label={t('weak.search')} value={find} onChange={(v) => setParams({ find: v || undefined }, { replace: true })} />}
              {find && l.length === 0 && <p className="text-soft">{t('weak.nothing', { text: find })}</p>}
              {(!find || part('now').length > 0) && <Section title={t('weak.now')} description={t('weak.nowWhat')}>{part('now').length ? show('now', part('now')) : <State tone="success">{t('weak.nowNone')}</State>}</Section>}
              {part('soon').length > 0 && <Section title={t('weak.soon')} description={t('weak.soonWhat')}>{show('soon', part('soon'))}</Section>}
              {later.length > 0 && <Disclosure title={t('weak.laterCount', { count: later.length })}>{show('later', later)}</Disclosure>}
              {off.length > 0 && <Disclosure title={t('weak.asideCount', { count: off.length })}>{show('aside', off)}</Disclosure>}
              <Section title={t('weak.seen')}>
                <ul className="list-disc pl-5">
                  <li>{w.compared > 0 ? t('weak.compared', { count: w.compared }) : t('weak.comparedNone')}{w.dataAt && <> <Time at={w.dataAt} /></>}</li>
                  <li>{w.listsAt ? <>{t('weak.lists')} <Time at={w.listsAt} /></> : t('weak.listsNone')}</li>
                  <li>{w.attacks ? <>{t('weak.attacks')} <Time at={w.attacks} /></> : t('weak.attacksNone')}</li>
                  {w.unchecked.length > 0 && <li>{t('weak.unchecked', { list: w.unchecked.map((p) => p.name).join(', ') })}</li>}
                  <li>{t('weak.containers')}</li>
                </ul>
              </Section>
              {aside && <AsideDialog action="security.weak.aside" back={back} id={aside.key} name={aside.name} invalidate={[get, 'security.score.get']} title={t('weak.asideTitle', { name: aside.name })} what={t('weak.asideWhat')} onClose={() => setAside(null)} />}
            </div>
          );
        }}
      </View>
      {settings && state.data && <Settings now={state.data.settings} onClose={() => setSettings(false)} />}
    </Page>
  );
}

function Entries({ label, entries, onAside }: { label: string; entries: WeakEntry[]; onAside: (e: WeakEntry) => void }) {
  const t = useT('sec');
  const again = useAction<{ key: string; until: string; reason: string }>(back, { invalidate: [get], done: () => t('aside.ended') });
  const packages = useCan('packages.read');
  return (
    <>
      <List label={label} items={entries.slice(0, shown)} itemKey={(e) => e.key} render={(e) => (
        <div className="flex flex-col gap-1">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-semibold [overflow-wrap:anywhere]">{e.layer === 'restart' ? t('weak.restartOf', { name: e.name }) : e.name}</h3>
            {e.project && <Badge>{e.project.name}</Badge>}
            {e.layer !== 'restart' && <Grade severity={e.severity} />}
            {e.attacked.length > 0 && <State tone="danger">{t('weak.attacked')}</State>}
          </div>
          {e.title && <p className="[overflow-wrap:anywhere]">{e.title}</p>}
          <p className="text-small text-soft [overflow-wrap:anywhere]">
            {[e.version && t('weak.version', { version: e.version }), e.count > 0 && t('weak.count', { count: e.count }), e.holes.slice(0, 4).join(', ')].filter(Boolean).join(' · ')}
          </p>
          {e.layer !== 'restart' && <p>{t(`weak.running.${e.running}`, { users: e.users.slice(0, 5).join(', ') || e.programs.slice(0, 5).join(', ') || '–' })} {t(`weak.world.${e.world}`)}</p>}
          {e.reasons.length > 0 && <p className="text-small text-soft">{t('weak.because', { list: e.reasons.map((r) => word(t, 'weak.reason', r)).join(', ') })}</p>}
          <p><span className="font-semibold">{t('score.next')}</span> {t(`weak.fix.${e.fix}`, { to: e.to || '–', users: e.users.slice(0, 8).join(', ') || e.programs.slice(0, 8).join(', ') || e.name })}</p>
          {e.fix === 'none' && <ul className="list-disc pl-5 text-small"><li>{t('weak.reduce.door')}</li><li>{t('weak.reduce.stop')}</li><li>{t('weak.reduce.watch')}</li></ul>}
          {e.aside && <AsideLine aside={e.aside} />}
          <div className="flex flex-wrap gap-2 pt-1">
            {e.layer === 'system' && e.fix === 'update' && packages && <Button small aria-label={t('weak.updateOf', { name: e.name })} onClick={() => openApp('packages', { tab: 'updates' })}>{t('weak.update')}</Button>}
            {e.project && <Button small aria-label={t('weak.projectOf', { name: e.project.name })} onClick={() => openObject(e.project!)}>{t('weak.project')}</Button>}
            {e.layer === 'restart' && e.users[0] && <Button small aria-label={t('weak.serviceOf', { name: e.users[0] })} onClick={() => openApp('services', { service: e.users[0] })}>{t('weak.service')}</Button>}
            {e.aside
              ? <Button small busy={again.busy} aria-label={t('aside.endOf', { name: e.name })} onClick={() => again.run({ key: e.key, until: '', reason: '' })}>{t('aside.end')}</Button>
              : <Button small variant="quiet" aria-label={t('weak.asideOf', { name: e.name })} onClick={() => onAside(e)}>{t('weak.asideGo')}</Button>}
          </div>
        </div>
      )} />
      {entries.length > shown && <p className="text-small text-soft">{t('weak.cut', { count: entries.length - shown })}</p>}
    </>
  );
}

const reasons = ['attacked', 'reachable', 'severe'];

function Settings({ now, onClose }: { now: WeakSettings; onClose: () => void }) {
  const t = useT('sec');
  const [outside, setOutside] = useState(now.outside);
  const [urgent, setUrgent] = useState(now.urgent);
  const go = useAction<WeakSettings>('security.weak.settings', { faults: 'inline', invalidate: get, onDone: onClose, done: () => t('weak.saved') });
  return (
    <Dialog open onClose={onClose} title={t('weak.settings')}>
      <Form submit={t('weak.save')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ outside, urgent })} disabledReason={urgent.length ? undefined : t('weak.urgentNeeded')}>
        <Switch label={t('weak.outside')} hint={t('weak.outsideWhat')} checked={outside} onChange={setOutside} />
        <fieldset>
          <legend className="font-semibold">{t('weak.urgent')}</legend>
          <p className="text-small text-soft">{t('weak.urgentWhat')}</p>
          {reasons.map((r) => <Checkbox key={r} label={t(`weak.reason.${r}`)} checked={urgent.includes(r)} onChange={(on) => setUrgent((l) => (on ? [...l, r] : l.filter((x) => x !== r)))} />)}
        </fieldset>
      </Form>
    </Dialog>
  );
}
