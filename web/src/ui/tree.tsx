import { useVirtualizer } from '@tanstack/react-virtual';
import { ChevronRight, LoaderCircle, type LucideIcon } from 'lucide-react';
import { useId, useMemo, useRef, useState, type KeyboardEvent, type ReactNode } from 'react';
import { cx, useCore } from './base.ts';
import { ContextMenu, type MenuItem } from './layers.tsx';

export interface TreeNode {
  id: string;
  label: string;
  icon?: LucideIcon;
  /** Missing: a leaf. 'later': unknown until it is opened; load it in onExpand. */
  children?: TreeNode[] | 'later';
  mark?: ReactNode;
}
interface Line {
  node: TreeNode;
  level: number;
  parent: number;
  pos: number;
  of: number;
}

/** Nested things of any number. Arrow keys open, close and move; letters jump. */
export function Tree({ nodes, label, expanded, onExpand, selected, onSelect, onOpen, menu }: {
  nodes: TreeNode[]; label: string; expanded: ReadonlySet<string>;
  onExpand: (id: string, open: boolean) => void;
  selected?: string | null; onSelect?: (id: string) => void;
  /** Enter or double click. */
  onOpen?: (id: string) => void;
  menu?: (id: string) => MenuItem[];
}) {
  const c = useCore();
  const base = useId();
  const box = useRef<HTMLDivElement>(null);
  const [active, setActive] = useState<string | null>(null);
  const [focused, setFocused] = useState(false);
  const ctx = useRef<string | null>(null);
  const lines = useMemo(() => {
    const out: Line[] = [];
    const walk = (l: TreeNode[], level: number, parent: number) => l.forEach((node, i) => {
      out.push({ node, level, parent, pos: i + 1, of: l.length });
      if (Array.isArray(node.children) && expanded.has(node.id)) walk(node.children, level + 1, out.length - 1);
    });
    walk(nodes, 1, -1);
    return out;
  }, [nodes, expanded]);
  const v = useVirtualizer({ count: lines.length, getScrollElement: () => box.current, estimateSize: () => 28, overscan: 12 });
  const at = Math.max(0, lines.findIndex((l) => l.node.id === (active ?? selected)));
  const go = (i: number) => {
    const l = lines[Math.min(lines.length - 1, Math.max(0, i))];
    if (!l) return;
    setActive(l.node.id);
    v.scrollToIndex(lines.indexOf(l));
    onSelect?.(l.node.id);
  };
  const onKeyDown = (e: KeyboardEvent) => {
    const l = lines[at];
    if (!l || e.altKey || e.ctrlKey || e.metaKey) return;
    const open = expanded.has(l.node.id);
    if (e.key === 'ArrowDown') go(at + 1);
    else if (e.key === 'ArrowUp') go(at - 1);
    else if (e.key === 'Home') go(0);
    else if (e.key === 'End') go(lines.length - 1);
    else if (e.key === 'ArrowRight') {
      if (l.node.children && !open) onExpand(l.node.id, true);
      else if (open) go(at + 1);
    } else if (e.key === 'ArrowLeft') {
      if (open && l.node.children) onExpand(l.node.id, false);
      else if (l.parent >= 0) go(l.parent);
    } else if (e.key === 'Enter') (onOpen ?? onSelect)?.(l.node.id);
    else if (e.key.length === 1 && /\S/.test(e.key)) {
      const n = lines.findIndex((_, i) => lines[(at + 1 + i) % lines.length]!.node.label.toLowerCase().startsWith(e.key.toLowerCase()));
      if (n < 0) return;
      go((at + 1 + n) % lines.length);
    } else return;
    e.preventDefault();
  };
  const tree = (
    <div ref={box} role="tree" aria-label={label} tabIndex={0} data-inset-focus="" aria-activedescendant={focused && lines.length ? `${base}-${at}` : undefined} onKeyDown={onKeyDown}
      onFocus={() => setFocused(true)} onBlur={() => setFocused(false)}
      onContextMenuCapture={(e) => {
        ctx.current = (e.target as HTMLElement).closest<HTMLElement>('[data-id]')?.dataset['id'] ?? lines[at]?.node.id ?? null;
      }}
      className="h-full overflow-auto py-1">
      <div role="presentation" className="relative" style={{ height: v.getTotalSize() }}>
        {v.getVirtualItems().map((x) => {
          const { node, level, pos, of } = lines[x.index]!;
          const open = expanded.has(node.id);
          const Icon = node.icon;
          return (
            <div key={node.id} id={`${base}-${x.index}`} data-id={node.id} role="treeitem" aria-level={level} aria-posinset={pos} aria-setsize={of} aria-expanded={node.children ? open : undefined} aria-selected={node.id === selected}
              onClick={() => { setActive(node.id); onSelect?.(node.id); }} onDoubleClick={() => (onOpen ? onOpen(node.id) : node.children && onExpand(node.id, !open))}
              className={cx('absolute inset-x-0 top-0 flex h-7 items-center gap-1 pr-2 select-none', node.id === selected ? 'bg-tint' : 'hover:bg-hover', focused && x.index === at && 'outline-2 -outline-offset-2 outline-accent')}
              style={{ transform: `translateY(${x.start}px)`, paddingLeft: `${(level - 1) * 0.875 + 0.25}rem` }}>
              <span aria-hidden className="flex size-6 shrink-0 items-center justify-center" onClick={(e) => { if (!node.children) return; e.stopPropagation(); onExpand(node.id, !open); }}>
                {node.children && (open && node.children === 'later' ? <LoaderCircle size={14} className="turn text-soft" /> : <ChevronRight size={14} className={cx('text-soft', open && 'rotate-90')} />)}
              </span>
              {Icon && <Icon size={16} aria-hidden className="text-soft" />}
              <span className="min-w-0 flex-1 truncate" title={node.label}>{node.label}</span>{node.mark}
              {open && node.children === 'later' && <span className="sr-only">{c('loading')}</span>}
            </div>
          );
        })}
      </div>
    </div>
  );
  return menu ? <ContextMenu items={() => (ctx.current ? menu(ctx.current) : [])}>{tree}</ContextMenu> : tree;
}
