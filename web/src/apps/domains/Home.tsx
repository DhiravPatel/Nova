import { Globe, Plus, SearchX } from 'lucide-react';
import { useMemo, useRef } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, useAction } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Card, Notice, Page, SearchInput, Sparkline, Table, Toolbar, useSize, View, type MenuItem, type Point, type ViewState } from '@/ui';
import { EntranceSetup, ready } from './Entrance.tsx';
import type { Address, Overview } from './types.ts';
import { BrokenNotice, CertificateMark, gateName, reads, StateMark, useParams } from './work.tsx';

const rank = { failing: 0, waiting: 1, preparing: 2, works: 3, off: 4 } as const;
const HOUR = 3_600_000;
/** Requests of each of the last 24 hours, oldest first. */
const curve = (a: Address): Point[] => { const now = Math.floor(Date.now() / HOUR) * HOUR; const s = a.traffic?.series ?? []; return s.map((v, i) => [now - (s.length - 1 - i) * HOUR, v] as const); };

export function useDisconnect(name = '', done?: () => void) {
  const t = useT('dom');
  return useAction<{ id: string }>('domains.disconnect', {
    invalidate: reads, done: () => (name ? t('disconnect.done', { name }) : t('disconnect.doneShort')), undo: (_, i) => ({ action: 'domains.disconnect.back', input: i }), onDone: done,
  });
}

export function Home({ o, state }: { o: Overview; state: ViewState<Overview> }) {
  const t = useT('dom');
  const { go, p, set } = useParams();
  const text = p.search ?? '';
  const words = text.trim().toLowerCase();
  const off = useDisconnect();
  const list = useMemo(() => o.addresses.filter((a) => [a.shown, ...a.names, a.target, a.projectName].join(' ').toLowerCase().includes(words)).sort((a, b) => rank[a.state] - rank[b.state] || a.shown.localeCompare(b.shown)), [o.addresses, words]);
  const may = can('domains.manage');
  const open = ready(o.entrance);
  const menu = ([a]: Address[]): MenuItem[] => (!a ? [] : [
    { label: t('address.open'), run: () => go({ address: a.id }) },
    { label: t('address.traffic'), run: () => go({ address: a.id, part: 'traffic' }) },
    ...(may ? ['divider' as const, { label: t('disconnect.verb'), run: () => off.run({ id: a.id }) }] : []),
  ]);
  const problems = o.addresses.filter((a) => a.problem || a.state === 'failing').length;
  return (
    <Page toolbar={
      <Toolbar label={t('app.title')}>
        {may && <Button icon={Plus} variant={open ? 'primary' : 'normal'} onClick={() => go({ connect: true })}>{t('connect.open')}</Button>}
        <Toolbar.Space />
        {o.addresses.length > 0 && <SearchInput label={t('home.search')} value={text} onChange={(v) => set({ search: v || undefined }, { replace: true })} />}
      </Toolbar>
    }>
      <div className="flex h-full min-h-0 flex-col">
        {(!open || o.entrance.broken || problems > 0 || !o.entrance.running) && (
          <div className="flex max-h-full shrink-0 flex-col gap-3 overflow-auto p-(--pad) empty:hidden">
            {!open && <EntranceSetup o={o} />}
            {open && o.entrance.broken && <BrokenNotice server={{ kind: o.entrance.kind! }} broken={o.entrance.broken} />}
            {open && !o.entrance.running && <Notice tone="danger" title={t('entrance.stopped', { server: o.entrance.name })}>{t('entrance.stoppedBody')}</Notice>}
            {problems > 0 && <Notice tone="warning" title={t('home.problems', { count: problems })}>{t('home.problemsBody')}</Notice>}
          </div>
        )}
        {(open || o.addresses.length > 0) && (
          <div className="min-h-0 flex-1">
            <View state={state} isEmpty={() => !list.length}
              empty={o.addresses.length ? { icon: SearchX, title: t('home.noMatch'), body: t('home.noMatchBody', { text }), action: { label: t('home.clear'), run: () => set({ search: undefined }, { replace: true }) } } : { icon: Globe, title: t('home.empty'), body: t('home.emptyBody'), action: may ? { label: t('connect.open'), icon: Plus, run: () => go({ connect: true }) } : undefined }}>
              {() => <Addresses list={list} total={o.addresses.length} menu={menu} onOpen={(a) => go({ address: a.id })} />}
            </View>
          </div>
        )}
      </div>
    </Page>
  );
}

function Requests({ a }: { a: Address }) {
  const t = useT('dom');
  if (!a.record) return <span className="text-soft">{t('traffic.offShort')}</span>;
  if (!a.traffic) return <span>–</span>;
  return <span className="inline-flex items-center gap-2"><Sparkline points={curve(a)} width={72} /><span className="tabular-nums">{format.number(a.traffic.requests)}</span></span>;
}
function Trouble({ a, t }: { a: Address; t: T }) {
  const failed = a.traffic?.failed ?? 0;
  if (a.problem) return <span className="text-danger">{a.problem.message}</span>;
  return failed ? <span className="text-warning">{t('home.failed', { count: failed })}</span> : <span className="text-soft">{t('home.noProblem')}</span>;
}
function Guarded({ a }: { a: Address }) {
  const t = useT('dom');
  return a.protection.kind === 'none' ? <span className="text-soft">{gateName(t, 'none')}</span> : <Badge tone="info">{gateName(t, a.protection.kind)}</Badge>;
}

function Addresses({ list, total, menu, onOpen }: { list: Address[]; total: number; menu: (r: Address[]) => MenuItem[]; onOpen: (a: Address) => void }) {
  const t = useT('dom');
  const box = useRef<HTMLDivElement>(null);
  const { width } = useSize(box);
  return (
    <div ref={box} className="h-full">
      {width > 0 && width < 640 ? (
        <div className="h-full overflow-auto p-(--pad)">
          <p className="mb-2 text-small text-soft">{t('home.count', { count: list.length })}</p>
          <ul aria-label={t('home.title')} className="flex flex-col gap-3">
            {list.map((a) => (
              <li key={a.id}><Card title={display(a.shown)} onOpen={() => onOpen(a)} actions={<StateMark a={a} />}>
                <p className="[overflow-wrap:anywhere]">{display(a.target)}</p>
                <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-small"><CertificateMark c={a.certificate} />{a.protection.kind !== 'none' && <Guarded a={a} />}<span className="inline-flex items-center gap-2"><Requests a={a} />{a.record && a.traffic && <span className="text-soft">{t('home.inDay')}</span>}</span></div>
                {(a.problem || !!a.traffic?.failed) && <p className="text-small"><Trouble a={a} t={t} /></p>}
              </Card></li>
            ))}
          </ul>
        </div>
      ) : (
        <Table<Address> label={t('home.title')} rows={list} rowKey={(a) => a.id} onOpen={onOpen} menu={menu} fileName="addresses" summary={list.length === total ? t('home.count', { count: total }) : t('home.countOf', { count: list.length, total })} columns={[
          { id: 'name', header: t('col.address'), value: (a) => a.shown, cell: (a) => <span title={a.names.join(', ')}>{display(a.shown)}</span> },
          { id: 'state', header: t('col.state'), value: (a) => rank[a.state], width: 150, cell: (a) => <StateMark a={a} /> },
          { id: 'target', header: t('col.target'), value: (a) => a.target, cell: (a) => display(a.target) },
          { id: 'certificate', header: t('col.certificate'), value: (a) => a.certificate?.end, width: 200, hideBelow: 760, cell: (a) => <CertificateMark c={a.certificate} /> },
          { id: 'protection', header: t('col.protection'), value: (a) => a.protection.kind, width: 130, hideBelow: 880, cell: (a) => <Guarded a={a} /> },
          { id: 'requests', header: t('col.requests'), value: (a) => a.traffic?.requests, width: 160, cell: (a) => <Requests a={a} /> },
          { id: 'problems', header: t('col.problems'), value: (a) => a.problem?.message ?? a.traffic?.failed, hideBelow: 980, cell: (a) => <Trouble a={a} t={t} /> },
        ]} />
      )}
    </div>
  );
}
