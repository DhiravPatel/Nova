import { Download, SlidersHorizontal } from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { useT } from '@/i18n';
import { can, download, format, openApp, useStream } from '@/sdk';
import { display } from '@/shared/names';
import { absolute, places } from '@/shared/terminal';
import { ansi, Button, CopyButton, IconButton, Menu, Notice, SearchInput, Segmented, StepLines, StepLog, Toolbar, type LogLink } from '@/ui';
import type { App, LogNews, RunDetails, RunStep } from './types.ts';
import { has, isOn, StepMark, stepTitle, Took, useNow } from './work.tsx';

type Show = 'steps' | 'all' | 'errors';
const SILENT = 60_000;

/** Links for places inside of the project; packages and tools are not the person's files. */
export function linksOf(app: Pick<App, 'folder' | 'plan' | 'mine'> | undefined, label: (file: string, line: number) => string, open: (path: string, line: number, col?: number) => void) {
  const folder = app?.folder;
  if (!folder) return undefined;
  const base = app.plan.dir ? `${folder}/${app.plan.dir}` : folder;
  return (text: string): LogLink[] => places(text).flatMap((x) => {
    if (x.path.startsWith('~')) return [];
    const path = absolute(x.path, base, '');
    if (!path.startsWith(`${folder}/`) || /\/(node_modules|site-packages|\.venv|venv|vendor)\//.test(path)) return [];
    return [{ from: x.from, to: x.to, label: label(path.slice(folder.length + 1), x.line), run: () => open(path, x.line, x.col) }];
  });
}

/** The log of a run by steps: what worked is folded, what failed is open at its cause (DEP-06). */
export function RunLog({ run, app, full }: { run: RunDetails; app?: App; full?: boolean }) {
  const t = useT('dep');
  const [show, setShow] = useState<Show>('steps');
  const [words, setWords] = useState('');
  const [look, setLook] = useState({ colours: true, times: true, wrap: true });
  const [lines] = useState(() => new StepLines());
  const [news, setNews] = useState<ReadonlyMap<string, RunStep>>(new Map());
  const [own, setOwn] = useState<ReadonlyMap<string, boolean>>(new Map());
  const [jump, setJump] = useState<{ step: string; n: number; key: string }>();
  const heard = useRef(Date.now());
  const on = isOn(run);
  // Words are searched everywhere, not only in the steps that are open.
  const only: Show = show === 'steps' && words ? 'all' : show;
  const former = useRef(only);
  useLayoutEffect(() => {
    if (former.current === only) return;
    former.current = only;
    lines.clear();
  }, [only, lines]);
  const take = useCallback((m: LogNews) => {
    if (m.lines?.length) { lines.add(m.lines); heard.current = Date.now(); }
    if (m.step) { const s = m.step; heard.current = Date.now(); setNews((o) => new Map(o).set(s.id, s)); }
    if (m.quiet !== undefined) heard.current = Date.now() - m.quiet;
  }, [lines]);
  const stream = useStream<LogNews>('releases.log', { run: run.id, only }, take, { onGap: () => lines.clear() });
  useSyncExternalStore(lines.subscribe, () => lines.version);
  lines.layout({ words });

  const steps = useMemo(() => [...run.steps.map((s) => news.get(s.id) ?? s), ...[...news.values()].filter((n) => !run.steps.some((s) => s.id === n.id))], [run.steps, news]);
  const failed = steps.find((s) => s.state === 'failed');
  const cause = failed?.cause;
  useEffect(() => {
    if (failed && cause) setJump({ step: failed.id, n: cause.n, key: `cause ${cause.n} ${only}` });
  }, [failed?.id, cause?.n, only]); // eslint-disable-line react-hooks/exhaustive-deps -- a step arrives again and again as a new object

  const isOpen = (s: RunStep) => own.get(s.id) ?? (words ? lines.matches(s.id) > 0 : show === 'steps' ? s.state === 'running' || s.state === 'failed' : lines.count(s.id) > 0);
  // With `steps` the server only tells how far each step is; the lines of the open ones are asked for by step.
  const missing = only === 'steps' ? steps.filter((s) => isOpen(s) && s.state !== 'waiting' && s.state !== 'skipped') : [];
  const links = useMemo(() => (can('files.read') && has('editor') ? linksOf(app, (file, line) => t('log.open', { file: display(file), line }), (path, line, col) => openApp('editor', { path, line, col })) : undefined), [app, t]);
  const now = useNow(on, 5000);
  const quiet = on && steps.some((s) => s.state === 'running') ? now - heard.current : 0;
  const found = words ? steps.reduce((n, s) => n + lines.matches(s.id), 0) : 0;
  const seen = steps.filter((s) => isOpen(s));
  const flip = (k: keyof typeof look) => ({ label: t(`log.${k}`), checked: look[k], run: () => setLook({ ...look, [k]: !look[k] }) });

  return (
    <div className="flex h-full min-h-0 flex-col">
      {missing.map((s) => <Feed key={s.id} run={run.id} step={s.id} lines={lines} />)}
      <Toolbar label={t('log.bar')}>
        <Segmented<Show> label={t('log.show')} value={show} onChange={(v) => { setShow(v); setOwn(new Map()); }} options={(['steps', 'all', 'errors'] as const).map((value) => ({ value, label: t(`log.only.${value}`) }))} />
        <SearchInput landmark={false} label={t('log.search')} value={words} onChange={(v) => { setWords(v); setOwn(new Map()); }} />
        <Toolbar.Space />
        <Menu label={t('log.look')} align="end" items={[flip('colours'), flip('times'), flip('wrap')]} trigger={<IconButton icon={SlidersHorizontal} label={t('log.look')} />} />
        <CopyButton small={false} label={t('log.copy')} text={() => lines.text(seen.map((s) => ({ id: s.id, title: stepTitle(t, s) })), look.times ? (at) => format.time(at, true) : undefined)} />
        <IconButton icon={Download} label={t('log.save')} onClick={() => download('releases.log.save', { run: run.id })} />
      </Toolbar>
      {failed && cause && !full && (
        <div className="shrink-0 border-b border-line p-2">
          <Notice tone="danger" title={t(t.has(`known.${cause.key}.title`) ? `known.${cause.key}.title` : 'known.other.title', { step: stepTitle(t, failed) })}>
            {t.has(`known.${cause.key}.body`) && <p>{t(`known.${cause.key}.body`)}</p>}
            <p className="mt-1 max-h-20 overflow-auto font-mono text-small text-ink" tabIndex={0}>{ansi(cause.text).text}</p>
            <Button small className="mt-2" onClick={() => { setOwn((o) => new Map(o).set(failed.id, true)); setWords(''); setJump({ step: failed.id, n: cause.n, key: `asked ${Date.now()}` }); }}>{t('log.toCause')}</Button>
          </Notice>
        </div>
      )}
      {stream.fault && <div className="shrink-0 p-2"><Notice tone="warning" title={stream.fault.message} action={{ label: t('again'), run: stream.retry }} /></div>}
      {words && <p role="status" className="shrink-0 border-b border-line px-(--pad) py-1 text-small text-soft">{t('log.found', { count: found })}</p>}
      {quiet >= SILENT && <p className="shrink-0 border-b border-line px-(--pad) py-1 text-small text-warning">{t('log.silent', { count: Math.floor(quiet / 60_000) })}</p>}
      <div className="min-h-0 flex-1">
        <StepLog label={t('log.title')} lines={lines} follow={on} words={words} {...look} links={links} jump={jump} onToggle={(id, open) => setOwn((o) => new Map(o).set(id, open))}
          steps={steps.map((s) => ({
            id: s.id, title: stepTitle(t, s), open: isOpen(s), cause: s.cause?.n,
            note: s.cut ? t('log.cut') : lines.dropped(s.id) ? t('log.dropped', { count: lines.dropped(s.id) }) : undefined,
            state: <>{s.state === 'running' && s.startedAt ? <Took from={s.startedAt} /> : s.ms !== undefined && <span className="text-soft tabular-nums">{format.duration(s.ms)}</span>}<StepMark state={s.state} /></>,
          }))} />
      </div>
      <Spoken steps={steps} />
    </div>
  );
}

/** The lines of one step, for as long as it is open. */
function Feed({ run, step, lines }: { run: string; step: string; lines: StepLines }) {
  useStream<LogNews>('releases.log', { run, step, only: 'all' }, (m) => m.lines && lines.add(m.lines), { onGap: () => lines.clear(step) });
  return null;
}

/** Tells screen readers which step begins, ends or fails: the newest state, at most every two seconds, and never the lines. */
export function Spoken({ steps }: { steps: RunStep[] }) {
  const t = useT('dep');
  const at = steps.findLastIndex((s) => s.state !== 'waiting' && s.state !== 'skipped');
  const s = steps[at];
  const text = s ? t('log.spoken', { n: at + 1, total: steps.length, title: stepTitle(t, s), state: t(`step.state.${s.state}`) }) : '';
  const [said, setSaid] = useState('');
  const last = useRef(0);
  useEffect(() => {
    const x = setTimeout(() => { last.current = Date.now(); setSaid(text); }, Math.max(0, last.current + 2000 - Date.now()));
    return () => clearTimeout(x);
  }, [text]);
  return <p role="status" className="sr-only">{said}</p>;
}
