import { ChevronUp, Folder, LayoutGrid, LoaderCircle, Pin as PinIcon, PinOff, Plus, SquareStack, TriangleAlert, X, type LucideIcon } from 'lucide-react';
import { useRef, useState } from 'react';
import { tr } from '@/i18n';
import type { AppDef } from '@/sdk/apps.ts';
import { openObject } from '@/sdk/apps.ts';
import { jobs } from '@/sdk/jobs.ts';
import { useLook } from '@/sdk/look.ts';
import { can, me } from '@/sdk/me.ts';
import { ask } from '@/sdk/questions.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, useCore } from '@/ui/base.ts';
import { ContextMenu, Count, IconButton, Menu, Tooltip, useSize, type MenuItem } from '@/ui';
import { addPin, closeAll, desk, dropPin, focusWin, frontOf, hereOf, minimise, movePin, openWindow, pinKey, pinsOf, setPins, winTitle, type Pin, type Win } from './desk.ts';
import { keysOf } from './keymap.ts';
import { marksOf, notes, type Marks } from './feeds.ts';
import { launcherOpen } from './panels.ts';
import { allowedApp, appTitle } from './registry.ts';
import { prepareApp } from './Window.tsx';

interface Entry {
  key: string;
  label: string;
  icon: LucideIcon;
  app?: AppDef;
  pin?: Pin;
  windows: Win[];
  marks: Marks;
}

export function useDockEntries(): { pinned: Entry[]; running: Entry[] } {
  const d = useStore(desk);
  const items = useStore(notes).items;
  const all = useStore(jobs);
  useStore(me);
  const none: Marks = { running: false, unread: 0, attention: false };
  // Several applications can share a module; its marks appear at the first one only.
  const seen = new Set<string>();
  const entry = (app: AppDef, pin?: Pin): Entry => {
    const marks = seen.has(app.module) ? none : marksOf(app.module, items, all);
    seen.add(app.module);
    return { key: `app:${app.id}`, label: appTitle(app), icon: app.icon, app, pin, windows: hereOf(d).filter((w) => w.app === app.id), marks };
  };
  // A pin without the right for it leaves no gap, and its place is remembered.
  const pinned = pinsOf(d).flatMap((p): Entry[] => {
    if ('object' in p) return [{ key: pinKey(p), label: p.object.name, icon: Folder, pin: p, windows: [], marks: { ...none, attention: !!p.gone } }];
    const a = allowedApp(p.app);
    return a ? [entry(a, p)] : [];
  });
  const rest = [...new Set(hereOf(d).map((w) => w.app))].filter((id) => !pinned.some((e) => e.app?.id === id));
  return { pinned, running: rest.flatMap((id) => { const a = allowedApp(id); return a ? [entry(a)] : []; }) };
}

export function activate(e: Entry, newWindow = false) {
  if (e.pin && 'object' in e.pin) {
    if (!e.pin.gone) return void openObject(e.pin.object);
    const { name } = e.pin.object;
    void ask({ title: tr('core', 'dock.gone'), body: tr('core', 'dock.goneBody', { name }), verb: tr('core', 'dock.removeGone'), keep: tr('core', 'dock.keepGone') }).then((a) => a === 'yes' && dropPin(e.key));
    return;
  }
  const d = desk.get();
  const front = frontOf(d);
  if (!newWindow && front && e.windows.some((w) => w.id === front.id)) {
    // Again on the front application: the next of its windows, or out of the way.
    const others = d.stack.filter((id) => id !== front.id && e.windows.some((w) => w.id === id && !w.min));
    return others.length ? focusWin(others[0]!) : minimise(front.id);
  }
  openWindow(e.app!.id, undefined, { newWindow });
}

function useItems(e: Entry, order: string[]): () => MenuItem[] {
  const c = useCore();
  return () => {
    const i = order.indexOf(e.key);
    const at: MenuItem[] = e.pin
      ? [
          ...(i > 0 ? [{ label: c('dock.earlier'), run: () => movePin(e.key, order[i - 1]!) }] : []),
          ...(i < order.length - 1 ? [{ label: c('dock.later'), run: () => movePin(e.key, order[i + 1]!) }] : []),
          { label: c('dock.remove'), icon: PinOff, run: () => dropPin(e.key) },
        ]
      : [{ label: c('dock.keep'), icon: PinIcon, run: () => addPin({ app: e.app!.id }) }];
    if (!e.app) return at;
    const a = e.app;
    return [
      ...e.windows.map((w): MenuItem => ({ label: winTitle(w), icon: SquareStack, run: () => focusWin(w.id) })),
      ...(a.commands ?? []).filter((x) => x.dock && can(x.permission)).map((x): MenuItem => ({ label: tr(a.id, x.title), icon: x.icon, run: () => (x.run ? x.run() : openWindow(a.id, x.params)) })),
      { label: e.windows.length ? c('dock.newWindow') : c('app.open'), icon: Plus, run: () => openWindow(a.id, undefined, { newWindow: true }) },
      'divider', ...at,
      ...(e.windows.length ? ['divider' as const, { label: c('dock.closeAll', { count: e.windows.length }), icon: X, run: () => closeAll(a.id) }] : []),
    ];
  };
}

const SIZE = 44;
export function Dock() {
  const c = useCore();
  const { dockPosition: side, dockHides } = useLook();
  const { pinned, running } = useDockEntries();
  const front = useStore(desk, (d) => frontOf(d)?.app);
  const bar = useRef<HTMLDivElement>(null);
  const size = useSize(bar);
  const [near, setNear] = useState(false);
  const up = side !== 'bottom';
  const all = [...pinned, ...running];
  const room = Math.floor(((up ? size.height : size.width) || 1200) / SIZE) - 2;
  // Symbols never shrink; what does not fit goes into a menu.
  const shown = all.length > room ? all.slice(0, Math.max(1, room - 1)) : all;
  const rest = all.slice(shown.length);
  const order = pinned.map((e) => e.key);
  const urgent = all.some((e) => e.marks.attention);
  const hide = dockHides && !near;
  return (
    <nav ref={bar} aria-label={c('dock.label')}
      onPointerEnter={() => setNear(true)} onPointerLeave={() => setNear(false)} onFocus={() => setNear(true)} onBlur={(e) => !e.currentTarget.contains(e.relatedTarget) && setNear(false)}
      className={cx('relative z-(--z-bar) flex shrink-0 items-center justify-center', up ? 'h-full flex-col py-2' : 'w-full px-2',
        dockHides ? (up ? '-ml-13 w-13' : '-mt-13 h-13') : up ? 'w-14' : 'h-14', dockHides && side === 'right' && 'order-last', dockHides && side === 'left' && 'ml-0! -mr-13')}>
      {hide && urgent && <span role="status" className="absolute bottom-1 flex items-center gap-1 rounded-md bg-raised px-2 py-1 text-small text-danger shadow-layer"><TriangleAlert size={14} aria-hidden />{c('dock.attention')}</span>}
      <ul className={cx('flex items-center rounded-lg border border-line bg-panel p-0.5 transition-opacity duration-150', up && 'flex-col', hide && 'pointer-events-none opacity-0')}>
        <li><IconButton icon={LayoutGrid} label={c('dock.launcher')} keys={keysOf('launcher')} onClick={() => launcherOpen.set(true)} className="size-10!" /></li>
        <li aria-hidden className={up ? 'my-1 h-px w-6 bg-line' : 'mx-1 h-6 w-px bg-line'} />
        {shown.map((e, i) => (
          <li key={e.key} className={cx('flex items-center', up && 'flex-col')}>
            {i === pinned.length && i > 0 && <span aria-hidden className={up ? 'my-1 h-px w-6 bg-line' : 'mx-1 h-6 w-px bg-line'} />}
            <DockItem entry={e} order={order} active={!!e.app && front === e.app.id} side={side} />
          </li>
        ))}
        {rest.length > 0 && (
          <li>
            <Menu side={up ? undefined : 'top'} trigger={<IconButton plain icon={ChevronUp} label={c('dock.overflow', { count: rest.length })} className="size-10!" />}
              items={rest.map((e) => ({ label: e.label, icon: e.icon, run: () => activate(e) }))} />
          </li>
        )}
      </ul>
    </nav>
  );
}

function DockItem({ entry: e, order, active, side }: { entry: Entry; order: string[]; active: boolean; side: 'bottom' | 'left' | 'right' }) {
  const c = useCore();
  const items = useItems(e, order);
  const [over, setOver] = useState(false);
  const Icon = e.icon;
  const says = [e.windows.length > 0 && c('dock.open'), e.marks.unread > 0 && c('dock.unread', { count: e.marks.unread }), e.marks.running && c('dock.running'), e.marks.attention && c('dock.attention')].filter(Boolean).join(', ');
  const drag = !!e.pin;
  return (
    <ContextMenu items={items}>
      <span className={cx('rounded-md', over && 'bg-tint')}
        draggable={drag}
        onDragStart={(d) => { d.dataTransfer.setData('application/x-nova-pin', e.key); d.dataTransfer.effectAllowed = 'move'; }}
        onDragOver={(d) => { if (!drag || !d.dataTransfer.types.includes('application/x-nova-pin')) return; d.preventDefault(); setOver(true); }}
        onDragLeave={() => setOver(false)}
        onDrop={(d) => { setOver(false); const from = d.dataTransfer.getData('application/x-nova-pin'); if (!from) return; d.preventDefault(); movePin(from, e.key); }}>
        <Tooltip text={says ? `${e.label} (${says})` : e.label} side={side === 'left' ? 'right' : side === 'right' ? 'left' : 'top'}>
          <button type="button" aria-label={says ? `${e.label}, ${says}` : e.label} data-dock-app={e.app?.id} aria-current={active || undefined}
            onClick={(x) => activate(e, x.ctrlKey || x.metaKey)} onPointerEnter={() => e.app && prepareApp(e.app)} onFocus={() => e.app && prepareApp(e.app)}
            className={cx('relative flex size-10 items-center justify-center rounded-md hover:bg-hover', active ? 'bg-tint text-accent' : 'text-ink')}>
            <Icon size={21} aria-hidden strokeWidth={1.6} />
            {e.windows.length > 0 && <span aria-hidden className={cx('absolute bottom-0.5 h-[3px] rounded-full bg-accent', active ? 'w-4' : 'w-[3px]')} />}
            {e.marks.running && <LoaderCircle size={13} aria-hidden className="turn absolute right-0 bottom-0.5 rounded-full bg-panel text-info" strokeWidth={2.5} />}
            {e.marks.attention ? <TriangleAlert size={15} aria-hidden className="absolute -top-0.5 -right-0.5 rounded-sm bg-panel text-danger" strokeWidth={2.25} />
              : e.marks.unread > 0 && <span aria-hidden className="absolute -top-1 -right-1"><Count value={e.marks.unread} label="" /></span>}
          </button>
        </Tooltip>
      </span>
    </ContextMenu>
  );
}
export const resetDock = () => {
  setPins(() => []);
  desk.set((d) => ({ ...d, pins: null }));
};
