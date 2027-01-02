import { ArrowLeft, Ellipsis, Pencil, Play } from 'lucide-react';
import { useEffect } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, format, openObject, useWindow, useWish } from '@/sdk';
import { Button, Code, CodeBlock, Empty, Graph, IconButton, KeyValue, LinkButton, List, Menu, Notice, Page, Section, Time, Toolbar, View, type MenuItem } from '@/ui';
import { began, inZone, span, StandOf, StateOf, workOf } from './parts.tsx';
import type { Details, Runs, Schedule } from './types.ts';

/** One schedule: what it does, when, how it went, and whether it needs attention. */
export function Detail({ id, menu, start }: { id: string; menu: (s: Schedule) => MenuItem[]; start: (s: Schedule) => void }) {
  const t = useT('aut');
  const { setParams, setTitle } = useWindow();
  const on = ['schedule.*', 'run.finished'];
  const one = useWish<Details>('automation.get', { id }, { on, keep: true });
  const runs = useWish<Runs>('automation.runs', { id, show: 'all', limit: 10 }, { on, keep: true });
  const name = one.data?.name ?? '';
  useEffect(() => {
    setTitle(name);
    return () => setTitle('');
  }, [name, setTitle]);
  const back = () => setParams({ schedule: undefined, run: undefined });
  const s = one.data;
  const gone = one.fault?.code === 'NOT-FOUND';
  return (
    <Page toolbar={
      <Toolbar label={name || t('app.title')}>
        <IconButton icon={ArrowLeft} label={t('back')} onClick={back} />
        <span className="min-w-0 truncate font-semibold">{name}</span>
        {s && <StandOf of={s} />}
        <Toolbar.Space />
        {s?.manage && <Button icon={Pencil} onClick={() => setParams({ edit: s.id })}>{t('edit')}</Button>}
        {s?.run && <Button variant="primary" icon={Play} onClick={() => start(s)}>{t('runNow')}</Button>}
        {s && <Menu trigger={<IconButton icon={Ellipsis} label={t('actionsFor', { name })} />} items={() => menu(s).slice(1)} />}
      </Toolbar>}>
      {gone ? <Empty title={t('detail.gone')} action={{ label: t('back'), run: back }} /> : (
        <View state={one} skeleton="text">
          {(d) => (
            <div className="flex flex-col gap-6">
              <Attention of={d} />
              <Section title={t('detail.what')}>
                <CodeBlock label={t('detail.what')} text={workOf(d.what)} wrap />
                <KeyValue items={[
                  { label: t('detail.as'), value: d.what.kind === 'nova' ? t('detail.asNova', { owner: d.ownerName }) : t('detail.asValue', { owner: d.ownerName, account: d.account ?? '' }) },
                  ...(d.project ? [{ label: t('detail.project'), value: canOpenObject({ kind: 'project', id: d.project, name: d.projectName ?? '' }) ? <LinkButton onClick={() => openObject({ kind: 'project', id: d.project!, name: d.projectName ?? '' })}>{d.projectName ?? d.project}</LinkButton> : (d.projectName ?? d.project) },
                    { label: t('detail.env'), value: t(`env.${d.what.env ?? 'development'}`) }] : []),
                  ...(d.what.kind !== 'request' && d.what.kind !== 'nova' ? [{ label: t('detail.dir'), value: d.what.dir ? <Code>{d.what.dir}</Code> : d.project ? t('detail.dirProject') : t('detail.dirHome', { account: d.account ?? '' }) }] : []),
                  ...(d.what.vars.length ? [{ label: t('detail.vars'), value: <ul>{d.what.vars.map((v) => <li key={v.name}><Code>{`${v.name}=${v.value}`}</Code>{v.ask && <span className="text-soft"> {t('detail.ask')}</span>}</li>)}</ul> }] : []),
                  ...(d.origin ? [{ label: t('detail.origin'), value: t('detail.originValue', { time: format.dateTime(d.origin.at) }) }] : []),
                ]} />
              </Section>
              <Section title={t('detail.when')} description={d.words}>
                {d.times.length > 0 && <><p className="text-soft">{t('detail.times', { zone: d.zone })}</p><ul>{d.times.map((x) => <li key={x}>{inZone(x, d.zone)}</li>)}</ul></>}
                <KeyValue items={[
                  ...(d.spread > 0 ? [{ label: t('detail.spread'), value: t('detail.spreadUpTo', { time: span(d.spread) }) }] : []),
                  { label: t('detail.missed'), value: t(`missed.${d.missed}`) },
                ]} />
              </Section>
              <Section title={t('detail.runs')} actions={<Button small onClick={() => setParams({ schedule: undefined, tab: 'runs', of: d.id, show: undefined })}>{t('detail.allRuns')}</Button>}>
                {d.chart.length > 2 && <div className="mb-3"><Graph label={t('detail.chart')} height={120} min={0} gapMs={Infinity} value={(v) => format.duration(v)} series={[{ id: 'ms', name: t('detail.chartName'), points: d.chart.map((p) => [Date.parse(p.at), p.ms] as const) }]} marks={d.chart.filter((p) => p.state === 'failed').map((p) => ({ at: Date.parse(p.at), label: t('state.failed') }))} /></div>}
                <View state={runs} isEmpty={(x) => x.runs.length === 0} empty={{ title: t('empty.runs') }}>
                  {(x) => <List label={t('detail.runs')} items={x.runs} itemKey={(r) => r.id} onOpen={(r) => setParams({ schedule: d.id, run: r.id })} render={(r) => (
                    <span className="flex flex-wrap items-center justify-between gap-x-4 gap-y-1"><StateOf run={r} /><span className="flex gap-4 text-soft"><span>{r.ms > 0 && format.duration(r.ms)}</span><Time at={began(r)} /></span></span>
                  )} />}
                </View>
              </Section>
              <Section title={t('detail.limits')}>
                <KeyValue items={[
                  { label: t('detail.limit'), value: span(d.limits.seconds) },
                  ...(d.usualMs ? [{ label: t('detail.usual'), value: format.duration(d.usualMs) }] : []),
                  { label: t('detail.retry'), value: !d.limits.repeatable ? t('detail.harmful') : d.limits.retries ? t('detail.retryTimes', { count: d.limits.retries }) : t('detail.retryNever') },
                  { label: t('detail.overlap'), value: t(`overlap.${d.limits.overlap}`) },
                  { label: t('detail.priority'), value: t(`priority.${d.limits.priority}`) },
                  ...(d.limits.must ? [{ label: t('detail.must'), value: <Code>{d.limits.must}</Code> }] : []),
                  ...(d.limits.mustNot ? [{ label: t('detail.mustNot'), value: <Code>{d.limits.mustNot}</Code> }] : []),
                  { label: t('detail.keep'), value: t('detail.keepValue', { days: d.limits.keepDays, mb: d.limits.keepMb }) },
                ]} />
              </Section>
            </div>
          )}
        </View>
      )}
    </Page>
  );
}

function Attention({ of: d }: { of: Details }) {
  const t = useT('aut');
  const { setParams } = useWindow();
  const look = d.manage ? { label: t('edit'), icon: Pencil, run: () => setParams({ edit: d.id }) } : undefined;
  const bad = d.last && ['failed', 'interrupted', 'missed'].includes(d.last.state) ? d.last : undefined;
  return (
    <>
      {d.held && <Notice tone="danger" title={t('state.held')} action={look}>{d.says}</Notice>}
      {d.why && <Notice tone="warning" title={t('state.paused')}>{t(`why.${d.why}`, { owner: d.ownerName })}</Notice>}
      {bad && !d.running && !d.held && <Notice tone="danger" title={bad.says ?? t(`state.${bad.state}`)} action={{ label: t('run.about'), run: () => setParams({ schedule: d.id, run: bad.id }) }} />}
      {d.trend > 0 && <Notice tone="warning" title={t('detail.trend', { factor: format.number(Math.round(d.trend * 10) / 10) })}>{t('detail.trendBody')}</Notice>}
      {d.differs && <Notice tone="info" title={t('detail.differs')} action={look}>{t('detail.differsBody')}</Notice>}
    </>
  );
}
