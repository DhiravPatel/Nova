import { tr } from '@/i18n';
import { announce } from '@/sdk/announce.ts';
import { can } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { toFault } from '@/sdk/fault.ts';
import { uuid } from '@/sdk/store.ts';
import { wish } from '@/sdk/wish.ts';
import { BIN_DAYS, closeWin, desk, spaceOf, SPACES, unpack, unsaved, type Desk, type Space, type Win } from './desk.ts';

const t = (k: string, v?: Record<string, string | number>) => tr('shell', k, v);

/** "Workspace 2" if it has no name of its own. */
export const spaceName = (d: Desk, s: Space): string => s.name || t('spaces.numbered', { n: d.spaces.findIndex((x) => x.id === s.id) + 1 });
export const windowsIn = (d: Desk, s: Space): Win[] => d.windows.filter((w) => w.all || (w.space ?? d.spaces[0]!.id) === s.id);

export function goSpace(id: string): void {
  const d = desk.get();
  const s = d.spaces.find((x) => x.id === id);
  if (!s || d.space === id) return;
  desk.set((x) => ({ ...x, space: id }));
  announce(t('spaces.now', { name: spaceName(d, s), count: windowsIn(d, s).length }));
}
export function stepSpace(by: number): void {
  const d = desk.get();
  const i = d.spaces.findIndex((s) => s.id === d.space);
  goSpace(d.spaces[(i + by + d.spaces.length) % d.spaces.length]!.id);
}
const full = () => {
  const yes = desk.get().spaces.length >= SPACES;
  if (yes) notify({ tone: 'warning', key: 'spaces', text: t('spaces.full', { count: SPACES }), body: t('spaces.fullNext') });
  return yes;
};
export function addSpace(s: Omit<Space, 'id'> = { name: '' }): string | null {
  if (full()) return null;
  const id = uuid().slice(0, 8);
  desk.set((d) => ({ ...d, spaces: [...d.spaces, { ...s, name: s.name.trim().slice(0, 40), id }] }));
  goSpace(id);
  return id;
}
export const changeSpace = (id: string, p: Partial<Omit<Space, 'id'>>): void => desk.set((d) => ({ ...d, spaces: d.spaces.map((s) => (s.id === id ? { ...s, ...p, ...(p.name !== undefined && { name: p.name.trim().slice(0, 40) }) } : s)) }));

/** Takes a workspace away with its windows. It stays in the bin for seven days. */
export async function removeSpace(id: string): Promise<void> {
  if (desk.get().spaces.length < 2) return;
  const mine = (d: Desk) => d.windows.filter((w) => !w.all && (w.space ?? d.spaces[0]!.id) === id);
  // Text that is not saved would be lost, so each of these windows asks.
  for (const w of mine(desk.get())) if (unsaved.has(w.id) && !(await closeWin(w.id))) return;
  const d = desk.get();
  const space = d.spaces.find((s) => s.id === id);
  if (!space) return;
  const windows = mine(d);
  const ids = new Set(windows.map((w) => w.id));
  const i = d.spaces.indexOf(space);
  const spaces = d.spaces.filter((s) => s !== space);
  const name = spaceName(d, space);
  // The windows of the first workspace may have no mark; they must not wander to the next one.
  desk.set({ ...d, spaces, space: d.space === id ? spaces[Math.max(0, i - 1)]!.id : d.space, windows: d.windows.filter((w) => !ids.has(w.id)), stack: d.stack.filter((x) => !ids.has(x)), bin: [...d.bin.filter((b) => b.space.id !== id), { space: { ...space, name: space.name || name }, windows, at: Date.now() }].slice(-SPACES) });
  notify({ text: t('spaces.removed', { name, days: BIN_DAYS }), key: 'space-removed', undo: () => restoreSpace(id) });
}
export function restoreSpace(id: string): void {
  const b = desk.get().bin.find((x) => x.space.id === id);
  if (!b || full()) return;
  desk.set((d) => {
    const old = new Set(d.windows.map((w) => w.id));
    const windows = b.windows.filter((w) => !old.has(w.id)).map((w) => ({ ...w, space: id }));
    return { ...d, spaces: [...d.spaces, b.space], space: id, windows: [...d.windows, ...windows], stack: [...d.stack, ...windows.map((w) => w.id)], bin: d.bin.filter((x) => x !== b) };
  });
}
export const emptyBin = (): void => desk.set((d) => ({ ...d, bin: [] }));

export function moveToSpace(win: string, space: string): void {
  const d = desk.get();
  const s = d.spaces.find((x) => x.id === space);
  if (!s) return;
  desk.set({ ...d, windows: d.windows.map((w) => (w.id === win ? { ...w, space, all: undefined } : w)) });
  notify({ key: 'space-moved', text: t('spaces.moved', { name: spaceName(d, s) }), action: { label: t('spaces.follow'), run: () => goSpace(space) } });
}
/** Shows a window in every workspace, or only in this one again. */
export const everywhere = (win: string): void => desk.set((d) => ({ ...d, windows: d.windows.map((w) => (w.id === win ? { ...w, all: w.all ? undefined : true, space: d.space } : w)) }));

// ---- Projects ----------------------------------------------------------------

/** The project is gone: the workspace stays as an ordinary one (DSK-05-E1). */
export function untie(project: string): void {
  const d = desk.get();
  const hit = d.spaces.filter((s) => s.project?.id === project);
  if (!hit.length) return;
  desk.set({ ...d, spaces: d.spaces.map((s) => (s.project?.id === project ? { id: s.id, name: s.name || s.project.name.slice(0, 40) } : s)) });
  notify({ key: 'DSK-05-E1', tone: 'warning', text: t('spaces.projectGone'), body: t('spaces.projectGoneNext', { name: spaceName(d, hit[0]!) }) });
}
/** Asks for the projects that belong to workspaces: one may have been deleted while nobody was here. */
export async function checkTies(): Promise<void> {
  if (!can('projects.read')) return;
  for (const id of new Set(desk.get().spaces.flatMap((s) => (s.project ? [s.project.id] : [])))) {
    try {
      await wish('projects.get', { project: id }, { interactive: false, reading: true });
    } catch (e) {
      if (toFault(e).status === 404) untie(id);
    }
  }
}

interface Template { name: string; windows: Win[] }
/** The workspace of a project: the one that is there, otherwise a copy of the project's standard one. */
export async function openProjectSpace(project: { id: string; name: string; path?: string }): Promise<void> {
  const there = desk.get().spaces.find((s) => s.project?.id === project.id);
  if (there) return goSpace(there.id);
  let template: unknown;
  try {
    template = (await wish<{ workspace?: unknown }>('desktop.workspace.get', { project: project.id }, { interactive: false, reading: true })).workspace;
  } catch {
    // Without the standard one an empty workspace is a good start as well.
  }
  const id = addSpace({ name: project.name, project: { id: project.id, name: project.name, ...(project.path && { path: project.path }) } });
  if (!id) return;
  // It was written by somebody else, so it goes through the same checks as a stored layout.
  const l = !template ? null : unpack({ v: 1, desk: { windows: (template as Template).windows, stack: [] } });
  if (!l) return;
  const own = (w: Win): Win => (w.app === 'terminal' ? { ...w, title: '', params: { project: project.id } } : w);
  const windows = l.desk.windows.map(own).map((w) => ({ ...w, id: uuid().slice(0, 8), space: id, all: undefined }));
  desk.set((d) => ({ ...d, windows: [...d.windows, ...windows], stack: [...d.stack, ...windows.map((w) => w.id)] }));
}
/** What colleagues get a copy of: the windows, without what belongs to one person or moment. */
export function templateOf(d: Desk): Template {
  const s = spaceOf(d);
  return { name: spaceName(d, s), windows: windowsIn(d, s).map(({ space: _, all: __, ...w }) => (w.app === 'terminal' ? { ...w, title: '', params: s.project ? { project: s.project.id } : {} } : w)) };
}
