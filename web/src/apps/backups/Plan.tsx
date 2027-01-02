import { ArrowLeft, Pencil, Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Dialog, Disclosure, Empty, KeyValue, List, Page, Section, State, Time, Toolbar, View } from '@/ui';
import { KeepDialog } from './Keep.tsx';
import { PlanState } from './Overview.tsx';
import { PlanForm } from './PlanForm.tsx';
import type { Overview, Plan, Test } from './types.ts';
import { HealthMark, isVolume, keepWords, targetName, useGo } from './work.tsx';

export function PlanPage({ o, id }: { o: Overview; id: string }) {
  const t = useT('bkp');
  const go = useGo();
  const [at, setAt] = useState<'edit' | 'keep'>();
  const p = o.plans.find((x) => x.id === id);
  const remove = useAction<{ plan: string; name: string }, Plan>('backups.plan.remove', {
    invalidate: 'backups.overview', onDone: () => go({}), done: (_, i) => t('plan.removed', { name: i.name }), undo: (plan) => ({ action: 'backups.plan.back', input: { plan } }),
  });
  if (!p) return <Empty title={t('plan.gone')} action={{ label: t('back.all'), run: () => go({}) }} />;
  const may = can('backups.manage');
  const covers = p.covers ?? [];
  return (
    <Page padded toolbar={
      <Toolbar label={p.name}>
        <Button icon={ArrowLeft} onClick={() => go({})}>{t('back.all')}</Button>
        <Toolbar.Space />
        {may && <Button icon={Pencil} onClick={() => setAt('edit')}>{t('plan.edit')}</Button>}
        {may && <Button icon={Trash2} busy={remove.busy} onClick={() => remove.run({ plan: p.id, name: p.name })}>{t('plan.remove')}</Button>}
      </Toolbar>
    }>
      <div className="mb-4 flex flex-wrap items-center gap-3"><h1 className="text-title font-semibold [overflow-wrap:anywhere]">{p.name}</h1><HealthMark health={p.health} /></div>
      <div className="mb-8"><PlanState p={p} o={o} /></div>
      <Section title={t('plan.covers')} description={p.everything ? t('plan.everything') : undefined}>
        {covers.length === 0 ? <p className="text-soft">{t('plan.coversNothing')}</p> : (
          <List label={t('plan.covers')} items={covers} itemKey={(c) => `${c.kind} ${c.id} ${c.dir ?? ''}`} render={(c) => (
            <div className="flex flex-wrap items-baseline justify-between gap-x-4">
              <span className="min-w-0 [overflow-wrap:anywhere]">{c.kind === 'records' ? t('kind.records') : c.kind === 'database' ? t(isVolume(c.id) ? 'part.volume' : 'part.database', { name: display(c.name) }) : display(c.kind === 'folder' ? (c.dir ?? c.name) : c.name)}</span>
              <span className="text-small text-soft">{c.last ? t('plan.coverLast', { time: format.ago(c.last) }) : t('plan.coverNever')}</span>
              {!!c.also?.length && <span className="w-full text-small text-soft">{t('plan.also', { list: format.list(c.also) })}</span>}
            </div>
          )} />
        )}
      </Section>
      <Section title={t('keep.title')} actions={may && <Button onClick={() => setAt('keep')}>{t('keep.change')}</Button>}><p>{keepWords(t, p.keep)}</p></Section>
      <Section title={t('test.title')} description={t('test.body', { often: p.test })}><Tests plan={p.id} o={o} /></Section>
      <Section title={t('plan.watch')}>
        <KeyValue items={[{ label: t('plan.missing'), value: t('plan.hours', { count: p.missing }) }, { label: t('plan.unusual'), value: format.percent(p.unusual / 100) }]} />
      </Section>
      {at === 'edit' && <Dialog open sticky size="large" onClose={() => setAt(undefined)} title={t('plan.editTitle', { name: p.name })}><PlanForm o={o} plan={p} onCancel={() => setAt(undefined)} onDone={() => setAt(undefined)} /></Dialog>}
      {at === 'keep' && <KeepDialog p={p} onClose={() => setAt(undefined)} />}
    </Page>
  );
}

function Tests({ plan, o }: { plan: string; o: Overview }) {
  const t = useT('bkp');
  const state = useWish<Test[]>('backups.tests', { plan }, { on: 'backup.*', keep: true });
  return (
    <View state={state} isEmpty={(l) => l.length === 0} skeleton="text" empty={{ title: t('test.none'), body: t('test.noneBody') }}>
      {(l) => (
        <List label={t('test.title')} items={l} itemKey={(x) => x.id} render={(x) => {
          const checks = x.checks ?? [];
          return (
            <div>
              <div className="flex flex-wrap items-center gap-x-4"><State tone={x.ok ? 'success' : 'danger'}>{t(x.ok ? 'test.ok' : 'test.bad')}</State><Time at={x.at} as="dateTime" />
                <span className="text-soft">{t('test.of', { time: format.dateTime(x.copyAt), target: targetName(t, o.targets, x.target) })}</span></div>
              {x.error && <p className="text-danger">{x.error.message} {x.error.next}</p>}
              {checks.length > 0 && <Disclosure title={t('test.checks', { count: checks.length })} open={!x.ok}>
                <ul>{checks.map((c, i) => <li key={i}><State tone={c.ok ? 'success' : 'danger'}><span className="whitespace-normal">{t(`check.${c.what === 'database' && c.name === c.part ? 'server' : c.what}.${c.ok ? 'ok' : 'bad'}`, { part: c.part, name: display(c.name ?? ''), count: c.n })}{!c.ok && c.why && t.has(`check.why.${c.why}`) ? ` ${t(`check.why.${c.why}`)}` : ''}</span></State></li>)}</ul>
              </Disclosure>}
            </div>
          );
        }} />
      )}
    </View>
  );
}
