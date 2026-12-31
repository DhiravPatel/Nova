import { ArrowDown, CircleStop, Pause, Play, Unplug } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, LinkButton, Notice, Page, State, Table, Toolbar, View } from '@/ui';
import type { Active, Activity, Connection } from './types.ts';
import { has } from './work.tsx';

const tones = { running: 'busy', open: 'warning', idle: 'off', undoing: 'warning', other: 'neutral' } as const;
interface EndIn { connection: string; id: number; /** Against meeting somebody else who has got the same number. */ user: string; how: 'query' | 'connection' }

/** Who does what at this moment, and who waits for whom. */
export function Activities({ c }: { c: Connection }) {
  const t = useT('dbs');
  const [paused, setPaused] = useState(false);
  const [idle, setIdle] = useState(false);
  const [undoing, setUndoing] = useState<number>();
  const state = useWish<Activity>('databases.activity', { connection: c.id }, { everyMs: paused ? undefined : 2000, keep: true });
  const entry = (id: number) => state.data?.list.find((x) => x.id === id);
  const end = useAction<EndIn, { ended: boolean; undoing: boolean; waiting: number }>('databases.end', {
    invalidate: 'databases.activity',
    done: (r, i) => (r.undoing ? null : t(r.waiting ? 'end.stillWaiting' : i.how === 'query' ? 'end.queryDone' : 'end.connectionDone', { count: r.waiting })),
    onDone: (r, i) => r.undoing && setUndoing(i.id),
    ask: (i) => {
      const x = entry(i.id);
      const who = x ? whoOf(x) : `#${i.id}`;
      return { title: t(i.how === 'query' ? 'end.askQuery' : 'end.askConnection', { who }), body: <div className="flex flex-col gap-2"><p>{t(i.how === 'query' ? 'end.bodyQuery' : 'end.bodyConnection')}</p>{x?.backup && <p className="text-warning">{t('end.backup')}</p>}{x?.nova && <p>{t('end.nova')}</p>}</div>, verb: t(i.how === 'query' ? 'end.query' : 'end.connection'), keep: t('end.keep') };
    },
  });
  const whoOf = (x: Active) => display(x.nova ? t('activity.nova') : x.programName || x.projectName || x.program || x.user || `#${x.id}`);
  const may = can('databases.control');
  const stop = (x: Active, how: EndIn['how']) => end.run({ connection: c.id, id: x.id, user: x.user, how });
  const buttons = (x: Active) => may && (
    <span className="flex flex-wrap gap-2">
      {x.state === 'running' && <Button small icon={CircleStop} onClick={() => stop(x, 'query')}>{t('end.query')}</Button>}
      <Button small icon={Unplug} variant={x.state === 'running' ? 'quiet' : 'normal'} onClick={() => stop(x, 'connection')}>{t('end.connection')}</Button>
    </span>
  );
  return (
    <Page toolbar={<Toolbar label={t('tab.activity')}><Button small icon={paused ? Play : Pause} onClick={() => setPaused(!paused)}>{t(paused ? 'activity.go' : 'activity.pause')}</Button><Checkbox label={t('activity.idle')} checked={idle} onChange={setIdle} /></Toolbar>}>
      <View state={state} isEmpty={(d) => !d.list.length} empty={{ title: t('activity.empty'), body: t('activity.emptyBody') }}>
        {(d) => {
          const byId = new Map(d.list.map((x) => [x.id, x]));
          const rows = d.list.filter((x) => idle || x.state !== 'idle' || x.blockedBy.length > 0 || d.chains.some((q) => q.head === x.id));
          return (
            <div className="flex h-full min-h-0 flex-col">
              <div className="flex max-h-[60%] shrink-0 flex-col gap-3 overflow-y-auto p-3 empty:hidden">
                {undoing !== undefined && byId.has(undoing) && <Notice tone="warning" title={t('end.undoing')} onClose={() => setUndoing(undefined)}>{t('end.undoingBody')}</Notice>}
                {d.chains.map((q) => {
                  const head = byId.get(q.head);
                  return (
                    <section key={q.head} aria-label={t('chain.title', { count: q.waiting.length })} className="rounded-md border border-warning p-3">
                      <h2 className="mb-2 font-semibold">{t('chain.title', { count: q.waiting.length })}</h2>
                      <div className="rounded-md border-2 border-warning bg-raised p-2">
                        <p className="flex flex-wrap items-center gap-2"><Badge tone="warning">{t('chain.head')}</Badge><strong>{head ? whoOf(head) : `#${q.head}`}</strong>{head && <span className="text-soft">{t(`activity.state.${head.state}`)}, {format.duration(head.openMs || head.sinceMs)}</span>}</p>
                        {head?.state === 'open' && <p>{t('chain.forgotten')}</p>}
                        {head?.text && <p className="truncate font-mono text-small" title={head.text}>{display(head.text)}</p>}
                        {head && <div className="mt-2">{buttons(head)}</div>}
                      </div>
                      <Waiting ids={q.waiting} head={q.head} byId={byId} name={whoOf} />
                    </section>
                  );
                })}
              </div>
              <div className="min-h-0 flex-1">
                <Table<Active> label={t('tab.activity')} rows={rows} rowKey={(x) => String(x.id)} fileName="activity" summary={t('activity.count', { shown: rows.length, count: d.list.length })}
                  menu={may ? ([x]) => (x ? [...(x.state === 'running' ? [{ label: t('end.query'), icon: CircleStop, run: () => stop(x, 'query') }] : []), { label: t('end.connection'), icon: Unplug, run: () => stop(x, 'connection') }] : []) : undefined}
                  columns={[
                    { id: 'who', header: t('activity.who'), value: whoOf, width: 200, cell: (x) => <span title={`#${x.id} ${x.user} ${x.address ?? ''}`}>{x.project && has('projects') ? <LinkButton onClick={() => openApp('projects', { project: x.project })}>{whoOf(x)}</LinkButton> : whoOf(x)} {x.backup && <Badge tone="info">{t('activity.backup')}</Badge>}{x.mine && <Badge>{t('activity.own')}</Badge>}</span> },
                    { id: 'state', header: t('col.state'), value: (x) => x.state, width: 170, cell: (x) => (x.blockedBy.length ? <State tone="warning">{t('activity.waits', { who: x.blockedBy.map((b) => (byId.get(b) ? whoOf(byId.get(b)!) : `#${b}`)).join(', ') })}</State> : <State tone={tones[x.state]}>{t(`activity.state.${x.state}`)}</State>) },
                    { id: 'since', header: t('activity.since'), value: (x) => x.sinceMs, width: 100, align: 'end', cell: (x) => format.duration(x.sinceMs) },
                    { id: 'text', header: t('history.text'), value: (x) => x.text, mono: true, sortable: false, cell: (x) => <span title={x.text}>{display((x.text ?? '').replace(/\s+/g, ' ')) || '–'}</span> },
                    { id: 'user', header: t('connect.user'), value: (x) => x.user, width: 120, hideBelow: 760 },
                  ]} />
              </div>
            </div>
          );
        }}
      </View>
    </Page>
  );
}

/** The queue behind the head. Whoever waits for somebody in the queue stands further in. */
function Waiting({ ids, head, byId, name }: { ids: number[]; head: number; byId: Map<number, Active>; name: (x: Active) => string }) {
  const t = useT('dbs');
  const [all, setAll] = useState(false);
  const depth = (id: number, seen: number[] = []): number => {
    const by = (byId.get(id)?.blockedBy ?? []).filter((b) => b !== head && ids.includes(b) && !seen.includes(b));
    return by.length ? 1 + Math.max(...by.map((b) => depth(b, [...seen, id]))) : 0;
  };
  const list = ids.map((id) => ({ id, deep: Math.min(6, depth(id)) })).sort((a, b) => a.deep - b.deep);
  const shown = all ? list : list.slice(0, 8);
  return (
    <>
      <ol aria-label={t('chain.waiting')} className="mt-1 flex flex-col gap-1">
        {shown.map(({ id, deep }) => { const x = byId.get(id); return <li key={id} style={{ marginLeft: `${deep * 1.25}rem` }} className="flex min-w-0 items-center gap-2"><ArrowDown size={15} aria-hidden className="shrink-0 rotate-180 text-warning" /><span className="shrink-0">{x ? name(x) : `#${id}`}</span><span className="shrink-0 text-small text-soft">{x ? t('chain.waitsFor', { time: format.duration(x.sinceMs), what: display(x.waitsFor ?? '') || t('chain.something') }) : ''}</span><span className="min-w-0 truncate font-mono text-small text-soft">{display(x?.text ?? '')}</span></li>; })}
      </ol>
      {list.length > shown.length && <div className="mt-2"><Button small onClick={() => setAll(true)}>{t('chain.more', { count: list.length - shown.length })}</Button></div>}
    </>
  );
}
