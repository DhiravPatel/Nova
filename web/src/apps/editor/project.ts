import { useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { can, isCancelled, notifyFault, toFault, useStream, useWish, wish } from '@/sdk';
import type { Doc } from './docs.ts';
import type { Engine } from './engine.ts';
import { Help, type Place } from './help.ts';
import { absolute, below } from './Jump.tsx';
import { Problems, type Problem, type Shown } from './problems.ts';
import type { CheckState } from './ProblemsPanel.tsx';

const none: Shown[] = [];
const nothing = () => () => {};
const zero = () => 0;
interface Found { problems: Omit<Problem, 'from'>[]; ran: string[]; missing: string[]; failed: { tool: string; said: string }[]; partial?: boolean }

/** What is known about the folder that is open: its helpers, its problems and what may run in it (EDT-06, EDT-07). */
export function useProject(engine: Engine | null, root: string | null, docs: Doc[]) {
  const [now, setNow] = useState<{ help: Help | null; problems: Problems } | null>(null);
  const watchers = useRef(new Set<(key: string) => void>());
  useEffect(() => {
    if (!engine) return;
    const problems = new Problems();
    const help = root ? new Help(engine, root) : null;
    if (help) {
      help.onProblems = (kind, path, list) => {
        // Without a kind the file was closed, whoever has spoken about it.
        for (const k of kind ? [kind] : help.links.keys()) problems.put(`helper:${k}`, list, path ?? undefined);
      };
      engine.helper = help;
      void help.look().catch(() => { /* The editor works without help. */ });
    }
    engine.onEdits = (key, edits) => {
      help?.edited(key, edits);
      problems.touch((root && below(root, key)) ?? key);
      watchers.current.forEach((f) => f(key));
    };
    setNow({ help, problems });
    return () => {
      engine.helper = null;
      engine.onEdits = () => {};
      help?.dispose();
      problems.dispose();
      setNow(null);
    };
  }, [engine, root]);
  const help = now?.help ?? null;
  const problems = now?.problems ?? null;
  useSyncExternalStore(help?.on ?? nothing, help?.get ?? zero);
  const list = useSyncExternalStore(problems?.on ?? nothing, problems?.get ?? (() => none));

  const open = root ? docs.filter((d) => d.state === 'ready' && !d.raised).flatMap((d) => below(root, d.path) ?? []).join('\n') : '';
  useEffect(() => help?.set(open ? open.split('\n') : []), [help, open]);

  // What the test of a protected file said stands in the same list (EDT-12).
  const refused = JSON.stringify(docs.flatMap((d): Problem[] => (d.refused ? [{ path: (root && below(root, d.path)) ?? d.path, line: d.refused.line || 1, severity: 'error', message: d.refused.message, source: d.raised?.checker ?? '', from: 'config' }] : [])));
  useEffect(() => problems?.put('config', JSON.parse(refused) as Problem[]), [problems, refused]);

  // A mark at a place that has moved would be worse than none.
  const ready = docs.filter((d) => d.state === 'ready').map((d) => d.path).join('\n');
  useEffect(() => {
    if (!engine) return;
    for (const key of ready ? ready.split('\n') : []) {
      engine.marks(key, list.filter((p) => !p.faded && (root ? absolute(root, p.path) : p.path) === key).map((p) => ({ line: p.line, col: p.col ?? 0, endLine: p.endLine ?? p.line, endCol: p.endCol ?? 0, severity: p.severity, message: p.message, source: p.sources.join(', '), unused: p.unused })));
    }
  }, [engine, ready, list, root]);

  const [check, setCheck] = useState<CheckState>({ busy: false });
  useEffect(() => setCheck({ busy: false }), [root]);
  const turn = useRef(0);
  /** Without a file the whole project. `quiet`: nobody has asked for it. */
  const look = useCallback(async (file: string | null, quiet = false) => {
    if (!problems || !root) return;
    const mine = ++turn.current;
    setCheck((c) => ({ ...c, busy: true }));
    try {
      const r = await wish<Found>('editor.check', { path: root, ...(file ? { file } : {}) });
      problems.put('check', r.problems.map((p) => ({ ...p, from: 'check' })), file ?? undefined);
      if (mine === turn.current) setCheck({ busy: false, ran: r.ran, missing: r.missing, failed: r.failed, partial: r.partial });
    } catch (e) {
      if (mine === turn.current) setCheck((c) => ({ ...c, busy: false }));
      if (!quiet && !isCancelled(e)) notifyFault(e);
    }
  }, [problems, root]);

  /** Trust belongs to the project if there is one, otherwise to this folder. */
  const trust = useCallback(async (): Promise<boolean> => {
    if (!help?.out) return false;
    try {
      if (help.out.project) await wish('projects.trust', { project: help.out.project, trusted: true });
      else await wish<Place>('editor.trust', { path: help.root, trusted: true });
      await help.look();
      return help.out.trusted;
    } catch (e) {
      if (!isCancelled(e)) notifyFault(e);
      return false;
    }
  }, [help]);
  const watch = useCallback((fn: (key: string) => void) => {
    watchers.current.add(fn);
    return () => void watchers.current.delete(fn);
  }, []);
  const out = help?.out ?? null;
  return { help, problems, list, check, look, trust, watch, trusted: !!out?.trusted, project: out?.project ?? null, name: out?.name ?? null };
}
export type ProjectState = ReturnType<typeof useProject>;

interface LastRun { id: string; state: string; startedAt: string }
interface ReleasedApp { name: string; project: string; envs: { last?: LastRun }[] }
/** EDT-07: the newest release of the project, if its build has failed. */
export function useFailedBuild(project: string | null, root: string | null, problems: Problems | null) {
  const apps = useWish<{ apps: ReleasedApp[] }>('apps.list', {}, { enabled: !!project && can('apps.read'), on: ['deployment.*', 'build.*'] });
  const last = useMemo(() => {
    return (apps.data?.apps ?? []).filter((a) => a.project === project).flatMap((a) => a.envs.flatMap((e) => (e.last ? [{ app: a.name, run: e.last }] : []))).sort((a, b) => b.run.startedAt.localeCompare(a.run.startedAt))[0];
  }, [apps.data, project]);
  const failed = last?.run.state === 'failed' ? last : null;
  const [wanted, setWanted] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const lines = useRef<string[]>([]);
  const wait = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(wait.current), []);
  useStream<{ lines?: { text: string }[] }>('releases.log', { run: wanted, only: 'all' }, (m) => {
    if (m.lines) lines.current = [...lines.current, ...m.lines.map((l) => l.text)].slice(-5000);
    clearTimeout(wait.current);
    // The log of a run that is over comes in one go.
    wait.current = setTimeout(() => {
      setWanted(null);
      void wish<Found>('editor.output.read', { path: root, lines: lines.current }).then((r) => problems?.put('release', r.problems.map((p) => ({ ...p, from: 'release' }))), (e: unknown) => notifyFault(toFault(e))).finally(() => setBusy(false));
    }, 400);
  }, { enabled: !!wanted });
  return { failed, busy, read: () => { if (!failed) return; lines.current = []; setBusy(true); setWanted(failed.run.id); } };
}
