import { CalendarClock, Eye, Pencil, Play, Plus, Repeat, RotateCw, Square, Trash2 } from 'lucide-react';
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, format, isCancelled, notifyFault, openApp, openObject, toFault, useAction, useCan, useStream, useWish, wish, type Job } from '@/sdk';
import { ansi, Button, Dialog, Empty, FaultNotice, Field, Form, IconButton, LineButton, Menu, Notice, State, TextInput, View, type MenuItem } from '@/ui';
import type { Problem } from './problems.ts';
import { shown } from './types.ts';

export interface Task { id: string; name: string; command: string; does?: string; from: string; dir?: string; group: 'start' | 'test' | 'build' | 'check' | 'format' | 'other'; server?: boolean }
export interface TaskState { project: string; task: string; name: string; phase: string; reason?: string; code: number; ports: number[]; startedAt?: string; endedAt?: string; detail?: string }
export interface TasksOut { tasks: Task[]; states: TaskState[]; partial?: boolean; trusted: boolean; missing: string[] }
interface Line { n: number; at: number; s: string; t: string }
interface News { lines: Line[]; problems: Omit<Problem, 'from'>[]; state?: TaskState; serves?: number; taken?: { port: number; program?: string; project?: string; dir?: string } }

const order = ['start', 'test', 'build', 'check', 'format', 'other'] as const;
export const running = (s?: TaskState): boolean => !!s && s.phase !== '' && s.phase !== 'ended';
const LINES = 5000;

/** The tasks of a project and everything that begins with them (EDT-18). */
export function useTasks(project: string | null) {
  const t = useT('edt');
  const may = useCan('projects.run');
  const list = useWish<TasksOut>('editor.tasks', { project }, { enabled: !!project && can('projects.read'), keep: true, on: ['project.task-finished', 'file.saved'] });
  const { retry } = list;
  const start = useCallback(async (task: string, anyway = false): Promise<boolean> => {
    try {
      await wish<Job>('editor.task.start', { project, task, ...(anyway ? { anyway } : {}) });
      retry();
      return true;
    } catch (e) {
      const f = toFault(e);
      if (f.code === 'EDT-18-E1') {
        const names = (f.data?.['managers'] as string[] | undefined) ?? [];
        const a = await ask({ title: f.message, body: names.length ? t('tasks.missing', { names: format.list(names) }) : f.next, verb: t('tasks.install'), other: { verb: t('tasks.anyway') }, keep: t('tasks.notNow') });
        if (a === 'yes') openApp('projects', { project, tab: 'dependencies' });
        return a === 'other' ? start(task, true) : false;
      }
      if (!isCancelled(f)) notifyFault(f);
      return false;
    }
  }, [project, retry, t]);
  const stop = useCallback((task: string) => wish('editor.task.stop', { project, task }).then(retry, (e: unknown) => { if (!isCancelled(e)) notifyFault(e); }), [project, retry]);
  return { list, start, stop, may };
}
export type Tasks = ReturnType<typeof useTasks>;

/** The run menu: what starts, tests and builds the project, in this order. */
export function runMenu(t: ReturnType<typeof useT>, x: Tasks, show: (task?: string) => void): MenuItem[] {
  const out: MenuItem[] = [];
  for (const g of order) {
    const l = x.list.data?.tasks.filter((k) => k.group === g).slice(0, 8) ?? [];
    if (l.length && out.length) out.push('divider');
    for (const k of l) {
      const on = running(x.list.data?.states.find((s) => s.task === k.id));
      out.push({ label: on ? t('tasks.showRunning', { name: shown(k.name) }) : t('tasks.run', { name: shown(k.name) }), icon: on ? Eye : Play, run: () => { show(k.id); if (!on) void x.start(k.id); }, ...(!on && !x.list.data?.trusted ? { disabledReason: t('tasks.trust') } : {}) });
    }
  }
  return [...out.slice(0, 30), ...(out.length ? ['divider' as const] : []), { label: t('tasks.all'), run: () => show() }];
}

export function TasksPanel({ project, tasks, chosen, onChoose, onTrust, onOpen, onProblems }: {
  project: string; tasks: Tasks; chosen: string | null; onChoose: (id: string | null) => void; onTrust: () => void;
  onOpen: (path: string, line: number, col: number) => void; onProblems: (group: string, list: Problem[], fresh: boolean) => void;
}) {
  const t = useT('edt');
  const [edit, setEdit] = useState<Task | 'new' | null>(null);
  const remove = useAction<{ project: string; task: string }>('editor.task.remove', { onDone: () => { onChoose(null); tasks.list.retry(); } });
  const task = tasks.list.data?.tasks.find((k) => k.id === chosen);
  if (task) return <Output key={task.id} project={project} task={task} tasks={tasks} onBack={() => onChoose(null)} onOpen={onOpen} onProblems={onProblems} />;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="min-h-0 flex-1 overflow-auto">
        <View state={tasks.list} isEmpty={(o) => !o.tasks.length} empty={{ title: t('tasks.none'), body: t('tasks.noneBody'), ...(tasks.may ? { action: { label: t('tasks.add'), run: () => setEdit('new') } } : {}) }}>
          {(o) => (
            <div className="flex flex-col gap-2 p-2">
              {!o.trusted && <Notice title={t('tasks.trust')} action={{ label: t('help.trustProject'), run: onTrust }}>{t('help.trustBody')}</Notice>}
              {o.partial && <p className="text-small text-soft">{t('tasks.partial')}</p>}
              <ul aria-label={t('tasks.title')} className="divide-y divide-line">
                {o.tasks.map((k) => {
                  const s = o.states.find((x) => x.task === k.id);
                  const on = running(s);
                  return (
                    <li key={k.id} className="flex items-center gap-2 py-1">
                      <LineButton onClick={() => onChoose(k.id)}><span className="min-w-0 flex-1">
                        <span className="font-semibold">{shown(k.name)}</span> <span className="text-small text-soft">{t(`tasks.group-${k.group}`)}{k.dir && ` · ${shown(k.dir)}`} · {k.from === 'own' ? t('tasks.own') : shown(k.from)}</span>
                        <span className="block truncate font-mono text-small text-soft">{shown(k.command)}</span>
                      </span></LineButton>
                      {s && <TaskMark state={s} />}
                      {tasks.may && (on ? <IconButton small icon={Square} label={t('tasks.stop', { name: shown(k.name) })} onClick={() => void tasks.stop(k.id)} />
                        : <IconButton small icon={Play} label={t('tasks.run', { name: shown(k.name) })} disabledReason={o.trusted ? undefined : t('tasks.trust')} onClick={() => { onChoose(k.id); void tasks.start(k.id); }} />)}
                      {tasks.may && k.from === 'own' && <Menu align="end" label={t('tasks.change', { name: shown(k.name) })} items={[{ label: t('tasks.edit'), icon: Pencil, run: () => setEdit(k) }, { label: t('tasks.remove'), icon: Trash2, danger: true, run: () => remove.run({ project, task: k.id }) }]} trigger={<IconButton small plain icon={Pencil} label={t('tasks.change', { name: shown(k.name) })} />} />}
                    </li>
                  );
                })}
              </ul>
              {tasks.may && <div className="flex flex-wrap gap-2"><Button small icon={Plus} onClick={() => setEdit('new')}>{t('tasks.add')}</Button>{can('automation.manage') && <Button small variant="quiet" icon={CalendarClock} onClick={() => openApp('automation', { edit: 'new' })}>{t('tasks.schedule')}</Button>}</div>}
            </div>
          )}
        </View>
      </div>
      {edit && <EditTask project={project} task={edit === 'new' ? null : edit} onClose={() => setEdit(null)} onDone={() => { setEdit(null); tasks.list.retry(); }} />}
    </div>
  );
}

function TaskMark({ state: s }: { state: TaskState }) {
  const t = useT('edt');
  if (running(s)) return <State tone="busy">{s.ports.length ? t('tasks.serves', { ports: format.list(s.ports.map(String)) }) : t('tasks.running')}</State>;
  if (!s.phase) return null;
  const ok = s.reason === 'exit';
  return <State tone={ok ? 'success' : s.reason === 'stop' ? 'off' : 'danger'}>{ok ? t('tasks.done') : s.reason === 'stop' ? t('tasks.stopped') : s.reason === 'memory' ? t('tasks.memory') : t('tasks.failed', { code: s.code })}</State>;
}

function EditTask({ project, task, onClose, onDone }: { project: string; task: Task | null; onClose: () => void; onDone: () => void }) {
  const t = useT('edt');
  const [name, setName] = useState(task?.name ?? '');
  const [command, setCommand] = useState(task?.command ?? '');
  const [dir, setDir] = useState(task?.dir ?? '');
  const save = useAction<object>('editor.task.save', { faults: 'inline', onDone });
  return (
    <Dialog open onClose={onClose} title={task ? t('tasks.edit') : t('tasks.add')} description={t('tasks.about')}>
      <Form submit={t('tasks.save')} busy={save.busy} fault={save.fault} onCancel={onClose} onSubmit={() => save.run({ project, ...(task ? { task: task.id } : {}), name, command, dir })}>
        <Field label={t('tasks.name')} required><TextInput autoFocus value={name} onChange={setName} /></Field>
        <Field label={t('tasks.command')} required hint={t('tasks.commandHint')}><TextInput mono value={command} onChange={setCommand} /></Field>
        <Field label={t('tasks.dir')} hint={t('tasks.dirHint')}><TextInput mono value={dir} onChange={setDir} /></Field>
      </Form>
    </Dialog>
  );
}

/** What a task writes, as it writes it. */
function Output({ project, task, tasks, onBack, onOpen, onProblems }: { project: string; task: Task; tasks: Tasks; onBack: () => void; onOpen: (path: string, line: number, col: number) => void; onProblems: (group: string, list: Problem[], fresh: boolean) => void }) {
  const t = useT('edt');
  const [lines, setLines] = useState<Line[]>([]);
  const [state, setState] = useState<TaskState | undefined>(tasks.list.data?.states.find((s) => s.task === task.id));
  const [serves, setServes] = useState<number | null>(null);
  const [taken, setTaken] = useState<News['taken'] | null>(null);
  const [places, setPlaces] = useState<Omit<Problem, 'from'>[]>([]);
  const [repeat, setRepeat] = useState(false);
  const last = useRef(0);
  const run = useRef('');
  const box = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  const group = `task:${task.id}`;
  const on = running(state);
  const stream = useStream<News>('editor.task.follow', { project, task: task.id }, (n) => {
    let begun = false;
    if (n.state) {
      // Every run begins with an empty page.
      if (n.state.startedAt && n.state.startedAt !== run.current) {
        begun = run.current !== '';
        run.current = n.state.startedAt;
        if (begun) { setLines([]); setPlaces([]); setServes(null); setTaken(null); last.current = 0; }
        onProblems(group, [], true);
      }
      setState(n.state);
      if (!running(n.state)) tasks.list.retry();
    }
    const fresh = n.lines.filter((l) => l.n > last.current);
    if (fresh.length) {
      last.current = fresh.at(-1)!.n;
      setLines((o) => [...o, ...fresh].slice(-LINES));
    }
    if (n.problems.length) {
      setPlaces((o) => [...o, ...n.problems].slice(-200));
      onProblems(group, n.problems.map((p) => ({ ...p, from: 'task' as const })), false);
    }
    if (n.serves) setServes(n.serves);
    if (n.taken) setTaken(n.taken);
  });
  useLayoutEffect(() => { if (stick.current && box.current) box.current.scrollTop = box.current.scrollHeight; }, [lines]);

  // Again after every change of a file, but not because of what the task itself has written.
  const again = useRef<ReturnType<typeof setTimeout>>(undefined);
  const latest = useRef({ on, ended: state?.endedAt });
  latest.current = { on, ended: state?.endedAt };
  useStream<{ path: string }>('editor.task.changes', { project }, () => {
    const { on: busy, ended } = latest.current;
    if (busy || (ended && Date.now() - Date.parse(ended) < 1500)) return;
    clearTimeout(again.current);
    again.current = setTimeout(() => void tasks.start(task.id).then((ok) => { if (!ok) setRepeat(false); }), 500);
  }, { enabled: repeat, whenHidden: 'keep' });
  useEffect(() => () => clearTimeout(again.current), []);

  const took = state?.startedAt && state.endedAt ? (Date.parse(state.endedAt) - Date.parse(state.startedAt)) / 1000 : null;
  const port = state?.ports[0] ?? serves;
  const shownLines = useMemo(() => lines.slice(-2000), [lines]);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-2 py-1">
        <Button small variant="quiet" onClick={onBack}>{t('tasks.all')}</Button>
        <span className="min-w-0 truncate font-semibold" title={shown(task.command)}>{shown(task.name)}</span>
        {state && <TaskMark state={state} />}
        {took !== null && !on && <span className="text-small text-soft">{format.duration(took)}</span>}
        <span className="flex-1" />
        {on && port && can('previews.open') && <Button small icon={Eye} onClick={() => openObject({ kind: 'port', id: String(port), name: String(port) })}>{t('tasks.preview')}</Button>}
        {tasks.may && <IconButton small icon={Repeat} label={t('tasks.repeat')} pressed={repeat} onClick={() => setRepeat(!repeat)} />}
        {tasks.may && (on ? <Button small icon={Square} onClick={() => void tasks.stop(task.id)}>{t('tasks.stopVerb')}</Button>
          : <Button small icon={state?.phase ? RotateCw : Play} disabledReason={tasks.list.data?.trusted ? undefined : t('tasks.trust')} onClick={() => void tasks.start(task.id)}>{state?.phase ? t('tasks.again') : t('tasks.runVerb')}</Button>)}
      </div>
      {taken && <div className="p-2"><Notice tone="warning" title={t('tasks.taken', { port: taken.port })} action={{ label: t('tasks.seePort'), run: () => openObject({ kind: 'port', id: String(taken.port), name: String(taken.port) }) }} onClose={() => setTaken(null)}>{t('tasks.takenBy', { program: shown(taken.program || '?'), where: shown(taken.dir ?? '') })}</Notice></div>}
      {places.length > 0 && !on && (
        <ul aria-label={t('tasks.places')} className="max-h-24 shrink-0 overflow-auto border-b border-line p-1 text-small">
          {places.slice(0, 50).map((p, i) => <li key={i}><LineButton onClick={() => onOpen(p.path, p.line, p.col ?? 1)}><span className="truncate"><span className="text-accent">{shown(p.path)}:{p.line}</span> {shown(p.message)}</span></LineButton></li>)}
        </ul>
      )}
      {stream.fault && !lines.length ? <div className="p-2"><FaultNotice fault={stream.fault} retry={stream.retry} /></div>
        : lines.length === 0 ? <Empty icon={Play} title={on ? t('tasks.quiet') : state?.phase ? t('tasks.silent') : t('tasks.never')} body={<span className="font-mono">{shown(task.command)}</span>} />
          : (
            <div ref={box} role="log" aria-label={t('tasks.output', { name: shown(task.name) })} tabIndex={0} data-inset-focus="" onScroll={(e) => { const b = e.currentTarget; stick.current = b.scrollHeight - b.scrollTop - b.clientHeight < 40; }} className="min-h-0 flex-1 overflow-auto p-2 font-mono text-small">
              {lines.length > shownLines.length && <p className="text-soft">{t('tasks.cut', { count: lines.length - shownLines.length })}</p>}
              {shownLines.map((l) => <Row key={l.n} line={l} />)}
            </div>
          )}
    </div>
  );
}
function Row({ line }: { line: Line }) {
  const { text, spans } = useMemo(() => ansi(line.t), [line.t]);
  const out = [];
  let at = 0;
  for (const s of spans) {
    if (s.from > at) out.push(text.slice(at, s.from));
    out.push(<span key={s.from} className={s.look}>{text.slice(s.from, s.to)}</span>);
    at = s.to;
  }
  out.push(text.slice(at));
  return <div className="whitespace-pre-wrap [overflow-wrap:anywhere]">{out}</div>;
}
