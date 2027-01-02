import { ArrowLeft, Bell, Check, Eye, FilePen, RotateCcw } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useWindow, useWish } from '@/sdk';
import { Badge, Button, Checkbox, CodeBlock, Dialog, Form, IconButton, KeyValue, Notice, Page, SearchInput, Section, Segmented, Select, Sparkline, Split, Table, Time, Toolbar, View, type MenuItem } from '@/ui';
import type { ErrorState, Group, GroupDetail, Groups, Tell } from './types.ts';

const states: ErrorState[] = ['open', 'seen', 'solved'];
const again = ['logs.errors', 'logs.errors.get'];
const line = (h: number[]) => h.map((v, i) => [i * 3_600_000, v] as const);

function useMark() {
  const t = useT('log');
  return useAction<{ ids: string[]; state: ErrorState; was?: ErrorState }>('logs.errors.set', {
    invalidate: again, done: (_, i) => t(`errors.done.${i.state}`, { count: i.ids.length }),
  });
}

/** Equal errors in groups (LOG-05). */
export function Errors() {
  const t = useT('log');
  const { params, setParams } = useWindow();
  const [text, setText] = useState('');
  const [tell, setTell] = useState(false);
  const [size, setSize] = useState(460);
  const state = states.includes(params.state as ErrorState) ? (params.state as ErrorState) : params.state === 'all' ? 'all' : 'open';
  const hours = typeof params.hours === 'number' ? params.hours : 24;
  const list = useWish<Groups>('logs.errors', { ...(state !== 'all' && { state }), ...(hours && { hours }), ...(text && { text }) }, { keep: true, on: 'error.*' });
  const mark = useMark();
  const id = typeof params.group === 'string' ? params.group : '';
  const menu = (rows: Group[]): MenuItem[] => states.filter((s) => rows.some((r) => r.state !== s)).map((s) => ({ label: t(`errors.mark.${s}`), icon: s === 'solved' ? Check : s === 'seen' ? Eye : RotateCcw, run: () => mark.run({ ids: rows.map((r) => r.id), state: s }) }));
  const table = (
    <Page toolbar={(
      <Toolbar label={t('tab.errors')}>
        <Segmented label={t('errors.state')} value={state} onChange={(v) => setParams({ state: v === 'open' ? undefined : v, group: undefined })} options={[...states.map((s) => ({ value: s, label: t(`errors.is.${s}`) })), { value: 'all' as const, label: t('errors.is.all') }]} />
        <Select small label={t('period')} value={String(hours)} onChange={(v) => setParams({ hours: Number(v) })} options={[1, 24, 168, 720, 0].map((h) => ({ value: String(h), label: t(h ? `last.${h * 3600}` : 'last.all') }))} />
        <div className="w-44"><SearchInput value={text} onChange={setText} label={t('errors.search')} /></div>
        <Toolbar.Space />
        <IconButton icon={Bell} label={t('errors.tell')} onClick={() => setTell(true)} />
      </Toolbar>
    )}>
      <View state={list} isEmpty={(d) => !d.groups.length} search={text ? { text, clear: () => setText('') } : undefined} tooMuch={list.data?.more ? { shown: list.data.groups.length, total: states.reduce((n, s) => n + (state === 'all' || s === state ? list.data!.counts[s] : 0), 0), hint: t('results.narrow') } : undefined}
        empty={{ title: state === 'open' && hours ? t('errors.none', { hours }) : t('errors.noneHere'), body: list.data?.lookedAt ? <>{t('errors.looked')} <Time at={list.data.lookedAt} /></> : t('errors.notYet') }}>
        {(d) => (
          <Table<Group> label={t('tab.errors')} rows={d.groups} rowKey={(g) => g.id} fileName="errors" selectable onOpen={(g) => setParams({ group: g.id })} menu={menu} columns={[
            { id: 'title', header: t('errors.title'), value: (g) => g.title, cell: (g) => <span className="flex min-w-0 items-center gap-2">{g.returned && <Badge tone="danger">{t('errors.returned')}</Badge>}<span className="truncate">{g.title}</span></span> },
            { id: 'state', header: t('errors.state'), value: (g) => t(`errors.is.${g.state}`), width: 80 },
            { id: 'count', header: t('errors.count'), value: (g) => g.count, cell: (g) => format.number(g.count), width: 80, align: 'end' },
            { id: 'hours', header: t('errors.day'), value: (g) => g.hours.reduce((a, b) => a + b, 0), cell: (g) => <Sparkline points={line(g.hours)} />, width: 100, hideBelow: 760 },
            { id: 'source', header: t('results.source'), value: (g) => (g.projectName ? `${g.projectName} · ${g.sourceName}` : g.sourceName), width: 160, hideBelow: 620 },
            { id: 'first', header: t('errors.first'), value: (g) => g.firstAt, cell: (g) => <Time at={g.firstAt} />, width: 120, hideBelow: 560 },
            { id: 'last', header: t('errors.last'), value: (g) => g.lastAt, cell: (g) => <Time at={g.lastAt} />, width: 120 },
          ]} />
        )}
      </View>
    </Page>
  );
  return (
    <>
      {id ? <Split label={t('entry.width')} size={size} onSize={setSize} min={260} detail start={table} end={<One key={id} id={id} />} /> : table}
      {tell && <TellMe onClose={() => setTell(false)} />}
    </>
  );
}

function One({ id }: { id: string }) {
  const t = useT('log');
  const { setParams } = useWindow();
  const state = useWish<GroupDetail>('logs.errors.get', { id }, { on: 'error.*' });
  const mark = useMark();
  const split = useAction<{ id: string; split: boolean }>('logs.errors.split', { invalidate: again, done: (_, i) => t(i.split ? 'errors.splitDone' : 'errors.joinDone'), undo: (_, i) => ({ action: 'logs.errors.split', input: { id: i.id, split: !i.split } }) });
  return (
    <Page toolbar={<Toolbar label={t('errors.one')}><IconButton icon={ArrowLeft} label={t('errors.back')} onClick={() => setParams({ group: undefined })} /><h2 className="font-semibold">{t('errors.one')}</h2></Toolbar>}>
      <View state={state} skeleton="text">
        {(g) => (
          <div className="flex flex-col gap-4 p-(--pad)">
            <h3 className="font-semibold [overflow-wrap:anywhere]">{g.title}</h3>
            {g.returned && <Notice tone="danger" title={t('errors.backAgain')}>{t('errors.backAgainBody')}</Notice>}
            {g.mixed && <Notice tone="warning" title={g.mixed.message} action={{ label: t('errors.split'), run: () => split.run({ id, split: true }) }}>{g.mixed.next}</Notice>}
            <div className="flex flex-wrap gap-2">{states.filter((s) => s !== g.state).map((s) => <Button key={s} small busy={mark.busy} onClick={() => mark.run({ ids: [id], state: s })}>{t(`errors.mark.${s}`)}</Button>)}{g.split && <Button small variant="quiet" onClick={() => split.run({ id, split: false })}>{t('errors.join')}</Button>}</div>
            <KeyValue items={[
              { label: t('errors.state'), value: <>{t(`errors.is.${g.state}`)}{g.by && <span className="text-soft"> · {g.by} · {g.byAt && <Time at={g.byAt} />}</span>}</> },
              { label: t('errors.count'), value: format.number(g.count) },
              { label: t('errors.first'), value: <Time at={g.firstAt} /> }, { label: t('errors.last'), value: <Time at={g.lastAt} /> },
              { label: t('results.source'), value: g.projectName ? `${g.projectName} · ${g.sourceName}` : g.sourceName },
              ...(g.release ? [{ label: t('errors.release'), value: <span>{g.release.app} · {g.release.env} · {g.release.title} <Time at={g.release.at} /></span> }] : []),
              ...(g.spot ? [{ label: t('errors.place'), value: <span className="inline-flex flex-wrap items-center gap-2"><span className="font-mono text-small">{g.spot.file}:{g.spot.line}</span>{g.spot.file.startsWith('/') && <Button small icon={FilePen} onClick={() => openApp('editor', { path: g.spot!.file, line: g.spot!.line })}>{t('entry.code')}</Button>}</span> }] : []),
            ]} />
            <Section title={t('errors.samples')} description={t('errors.samplesBody')}>
              {g.samples.length ? <ul className="flex flex-col gap-3">{g.samples.map((s, i) => (
                <li key={`${s.pos ?? ''} ${i}`} className="flex flex-col gap-1"><div className="flex items-center gap-2 text-small text-soft"><Time at={s.at} />{s.pos && <Button small variant="quiet" onClick={() => setParams({ view: undefined, group: undefined, sources: [s.source], entry: { source: s.source, pos: s.pos } })}>{t('entry.surroundings')}</Button>}</div><CodeBlock label={t('entry.text')} text={s.text} wrap maxHeight="12rem" /></li>
              ))}</ul> : <p className="text-soft">{t('errors.noSamples')}</p>}
            </Section>
          </div>
        )}
      </View>
    </Page>
  );
}

function TellMe({ onClose }: { onClose: () => void }) {
  const t = useT('log');
  const state = useWish<Tell>('logs.errors.tell');
  const [mine, setMine] = useState<Partial<Tell>>({});
  const save = useAction<Tell>('logs.errors.tell.set', { faults: 'inline', invalidate: 'logs.errors.tell', done: () => t('errors.tellDone'), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('errors.tell')} description={t('errors.tellBody')}>
      <View state={state} skeleton="text">
        {(d) => {
          const now = { ...d, ...mine };
          return <Form submit={t('errors.tellSave')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ new: now.new, returned: now.returned, many: now.many })}>
            {(['new', 'returned', 'many'] as const).map((k) => <Checkbox key={k} checked={now[k]} onChange={(v) => setMine((m) => ({ ...m, [k]: v }))} label={t(`errors.tells.${k}`)} hint={t(`errors.tells.${k}Hint`)} />)}
          </Form>;
        }}
      </View>
    </Dialog>
  );
}
