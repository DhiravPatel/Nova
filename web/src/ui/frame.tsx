import { ChevronRight, X, type LucideIcon } from 'lucide-react';
import { Tabs as RT } from 'radix-ui';
import { useLayoutEffect, useRef, useState, type DragEvent, type ReactNode, type RefObject } from 'react';
import { cx, useCore } from './base.ts';
import { IconButton } from './button.tsx';
import { ContextMenu, type MenuItem } from './layers.tsx';

/** The frame of an application: bar above, content, optional line below. */
export function Page({ toolbar, footer, children, padded }: { toolbar?: ReactNode; footer?: ReactNode; children: ReactNode; padded?: boolean }) {
  return (
    <div className="@container flex h-full min-h-0 flex-col">
      {toolbar}
      <div className={cx('min-h-0 flex-1', padded ? 'overflow-y-auto p-(--pad)' : 'overflow-hidden')}>{children}</div>
      {footer && <div className="shrink-0 border-t border-line px-(--pad) py-1.5 text-small text-soft">{footer}</div>}
    </div>
  );
}

export function Toolbar({ label, children }: { label: string; children: ReactNode }) {
  return <div role="group" aria-label={label} className="flex shrink-0 flex-wrap items-center gap-2 border-b border-line px-(--pad) py-2">{children}</div>;
}
/** Pushes the rest to the end. */
Toolbar.Space = () => <div className="min-w-0 flex-1" />;
Toolbar.Group = ({ label, children }: { label: string; children: ReactNode }) => <div role="group" aria-label={label} className="flex items-center gap-1">{children}</div>;

export function Section({ title, description, actions, children }: { title: string; description?: ReactNode; actions?: ReactNode; children: ReactNode }) {
  return (
    <section className="mb-8 last:mb-0">
      <div className="mb-3 flex flex-wrap items-end justify-between gap-2">
        <div><h2 className="text-title font-semibold">{title}</h2>{description && <div className="max-w-prose text-soft">{description}</div>}</div>
        {actions && <div className="flex gap-2">{actions}</div>}
      </div>
      {children}
    </section>
  );
}

/** One thing of several. With onOpen the title is a button and the whole card reacts. */
export function Card({ title, icon: Icon, onOpen, actions, children }: { title: string; icon?: LucideIcon; onOpen?: () => void; actions?: ReactNode; children?: ReactNode }) {
  return (
    <article className={cx('relative flex min-w-0 flex-col gap-2 rounded-md border border-line bg-raised p-4', onOpen && 'hover:border-edge')}>
      <div className="flex items-center gap-2">
        {Icon && <Icon size={18} aria-hidden className="text-soft" />}
        <h3 className="min-w-0 flex-1 font-semibold [overflow-wrap:anywhere]">
          {onOpen ? <button type="button" onClick={onOpen} className="rounded-sm text-start after:absolute after:inset-0">{title}</button> : title}
        </h3>
        {actions && <div className="relative z-1 flex gap-1">{actions}</div>}
      </div>
      {children}
    </article>
  );
}

export interface Tab {
  id: string;
  label: string;
  icon?: LucideIcon;
  /** Small mark behind the name, for example a number or "unsaved". */
  mark?: ReactNode;
  closable?: boolean;
}
/** Tabs that can be carried to another place, also between several lists with the same kind. Everything must be possible through `menu` as well. */
export interface TabDrag {
  /** Kind of what is carried, such as 'application/x-nova-tab'. */
  kind: string;
  /** What travels with a tab. */
  data: (id: string) => string;
  /** Something of this kind was let go in front of a tab, or behind the last one. */
  onDrop: (data: string, before?: string) => void;
}
/** Tabs with one panel. Delete closes a tab that can be closed. */
export function Tabs({ tabs, value, onChange, onClose, label, extra, menu, drag, children }: { tabs: Tab[]; value: string; onChange: (id: string) => void; onClose?: (id: string) => void; label: string; extra?: ReactNode; menu?: (id: string) => MenuItem[]; drag?: TabDrag; children: ReactNode }) {
  const c = useCore();
  const over = (e: DragEvent) => drag && e.dataTransfer.types.includes(drag.kind) && e.preventDefault();
  const drop = (e: DragEvent) => {
    const data = drag && e.dataTransfer.getData(drag.kind);
    if (!data) return;
    e.preventDefault();
    e.stopPropagation();
    drag.onDrop(data, (e.target as HTMLElement).closest<HTMLElement>('[data-tab]')?.dataset['tab']);
  };
  const strip = useRef<HTMLDivElement>(null);
  // In a narrow window the chosen tab may lie outside of the visible part.
  useLayoutEffect(() => {
    const s = strip.current;
    const tab = s?.querySelector<HTMLElement>('[role=tab][aria-selected=true]')?.parentElement;
    if (!s || !tab) return;
    const a = s.getBoundingClientRect();
    const b = tab.getBoundingClientRect();
    if (b.left < a.left || b.right > a.right) s.scrollLeft += b.left - a.left - (a.width - b.width) / 2;
  }, [value, tabs.length]);
  return (
    <RT.Root value={value} onValueChange={onChange} activationMode="manual" className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-end border-b border-line px-2">
        <div ref={strip} className="min-w-0 flex-1 overflow-x-auto [scrollbar-width:none]" onDragOver={over} onDrop={drop}>
          <RT.List aria-label={label} className="flex w-max">
            {tabs.map(({ icon: Icon, ...t }) => {
              const tab = (
              <div key={t.id} role="presentation" data-tab={t.id} draggable={drag ? true : undefined} onDragStart={drag && ((e) => { e.dataTransfer.setData(drag.kind, drag.data(t.id)); e.dataTransfer.effectAllowed = 'move'; })} className={cx('relative flex items-center border-b-2', t.id === value ? 'border-accent' : 'border-transparent')}>
                <RT.Trigger value={t.id} aria-keyshortcuts={t.closable ? 'Delete' : undefined} data-inset-focus="" onKeyDown={(e) => t.closable && e.key === 'Delete' && onClose?.(t.id)}
                  className={cx('flex h-control items-center gap-1.5 rounded-sm px-3 whitespace-nowrap', t.closable && 'pr-1', t.id === value ? 'font-semibold' : 'text-soft hover:text-ink')}>
                  {Icon && <Icon size={16} aria-hidden />}<span className="max-w-48 truncate">{t.label}</span>{t.mark}
                </RT.Trigger>
                {t.closable && onClose && <span aria-hidden><IconButton small plain tabIndex={-1} icon={X} label={c('tab.close', { name: t.label })} onClick={() => onClose(t.id)} /></span>}
              </div>
              );
              return menu ? <ContextMenu key={t.id} items={() => menu(t.id)}>{tab}</ContextMenu> : tab;
            })}
          </RT.List>
        </div>
        {extra && <div className="flex items-center pb-1">{extra}</div>}
      </div>
      <RT.Content value={value} tabIndex={-1} className="min-h-0 flex-1 overflow-auto outline-none">{children}</RT.Content>
    </RT.Root>
  );
}

/** Follows the size of an element. */
export function useSize(ref: RefObject<HTMLElement | null>): { width: number; height: number } {
  const [size, setSize] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const read = () => setSize((s) => (s.width === el.clientWidth && s.height === el.clientHeight ? s : { width: el.clientWidth, height: el.clientHeight }));
    read();
    const o = new ResizeObserver(read);
    o.observe(el);
    return () => o.disconnect();
  }, [ref]);
  return size;
}

/**
 * Two parts with a border that can be moved with the mouse and the arrow keys.
 * In a narrow window only one of them is visible: `detail` decides which.
 */
export function Split({ start, end, label, size: first = 240, min = 140, vertical, onSize, detail, narrowBelow = 560 }: {
  start: ReactNode; end: ReactNode; label: string;
  /** Size of the start in pixels. */
  size?: number; min?: number; vertical?: boolean; onSize?: (px: number) => void;
  /** Narrow windows show the end instead of the start. */
  detail?: boolean; narrowBelow?: number;
}) {
  const box = useRef<HTMLDivElement>(null);
  const { width, height } = useSize(box);
  const [px, setPx] = useState(first);
  const all = vertical ? height : width;
  const max = Math.max(min, all - min);
  const now = all ? Math.min(max, Math.max(min, px)) : px;
  const narrow = !vertical && width > 0 && width < narrowBelow;
  const put = (v: number, done = true) => {
    const n = Math.min(max, Math.max(min, v));
    setPx(n);
    if (done) onSize?.(n);
  };
  if (narrow) return <div ref={box} className="h-full min-h-0">{detail ? end : start}</div>;
  return (
    <div ref={box} className={cx('flex h-full min-h-0', vertical && 'flex-col')}>
      <div style={{ [vertical ? 'height' : 'width']: now }} className="min-h-0 min-w-0 shrink-0 overflow-auto">{start}</div>
      <div role="separator" tabIndex={0} aria-label={label} aria-orientation={vertical ? 'horizontal' : 'vertical'} aria-valuenow={Math.round(now)} aria-valuemin={min} aria-valuemax={Math.round(max)}
        className={cx('relative shrink-0 touch-none bg-line hover:bg-accent focus-visible:bg-accent after:absolute', vertical ? 'h-px cursor-row-resize after:inset-x-0 after:-inset-y-1' : 'w-px cursor-col-resize after:-inset-x-1 after:inset-y-0')}
        onKeyDown={(e) => {
          const by = { ArrowLeft: -16, ArrowUp: -16, ArrowRight: 16, ArrowDown: 16, Home: -Infinity, End: Infinity }[e.key];
          if (by === undefined || e.altKey) return;
          e.preventDefault();
          put(now + by);
        }}
        onPointerDown={(e) => {
          e.preventDefault();
          const el = e.currentTarget;
          el.setPointerCapture(e.pointerId);
          const from = (vertical ? e.clientY : e.clientX) - now;
          const move = (m: PointerEvent) => put((vertical ? m.clientY : m.clientX) - from, false);
          const up = (m: PointerEvent) => {
            el.removeEventListener('pointermove', move);
            put((vertical ? m.clientY : m.clientX) - from);
          };
          el.addEventListener('pointermove', move);
          el.addEventListener('pointerup', up, { once: true });
          el.addEventListener('pointercancel', () => el.removeEventListener('pointermove', move), { once: true });
        }} />
      <div className="min-h-0 min-w-0 flex-1 overflow-auto">{end}</div>
    </div>
  );
}

/** Where one is. The last part is the present place. */
export function Breadcrumbs({ parts, label }: { parts: { label: string; go?: () => void }[]; label: string }) {
  return (
    <nav aria-label={label} className="min-w-0">
      <ol className="flex min-w-0 items-center overflow-x-auto [scrollbar-width:none]">
        {parts.map((p, i) => (
          <li key={i} className="flex shrink-0 items-center">
            {i > 0 && <ChevronRight size={14} aria-hidden className="text-soft" />}
            {p.go && i < parts.length - 1
              ? <button type="button" onClick={p.go} data-inset-focus="" className="min-h-6 max-w-48 truncate rounded-sm px-1.5 text-soft hover:bg-hover hover:text-ink">{p.label}</button>
              : <span aria-current="page" className="max-w-64 truncate px-1.5 font-semibold">{p.label}</span>}
          </li>
        ))}
      </ol>
    </nav>
  );
}
