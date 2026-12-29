import { Copy, File, FilePlus2, FileSymlink, Folder, FolderOpen, SquareTerminal } from 'lucide-react';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, copyText, notify, openApp, toFault, useEvent, wish, type Fault } from '@/sdk';
import { FaultNotice, Tree, type MenuItem, type TreeNode } from '@/ui';
import { baseName, folderOf, join, shown, type Entry } from './types.ts';

/** The folder of the project. Every folder is read when it is opened, never before. */
export function FileTree({ root, selected, onOpen, onNew }: { root: string; selected: string | null; onOpen: (path: string) => void; onNew?: (dir: string) => void }) {
  const t = useT('edt');
  const [read, setRead] = useState<Record<string, Entry[]>>({});
  const [more, setMore] = useState<Record<string, number>>({});
  const [fault, setFault] = useState<Fault | null>(null);
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set([root]));
  const load = useCallback(async (dir: string) => {
    try {
      const o = await wish<{ entries: Entry[]; total: number }>('editor.tree', { path: dir });
      setRead((r) => ({ ...r, [dir]: o.entries }));
      setMore((m) => ({ ...m, [dir]: o.total - o.entries.length }));
      if (dir === root) setFault(null);
    } catch (e) {
      if (dir === root) setFault(toFault(e));
      else {
        setRead((r) => ({ ...r, [dir]: [] }));
        notify({ tone: 'warning', text: toFault(e).message });
      }
    }
  }, [root]);
  useEffect(() => {
    setOpen(new Set([root]));
    setRead({});
    void load(root);
  }, [root, load]);

  // The way to the open file is unfolded.
  useEffect(() => {
    if (!selected?.startsWith(root === '/' ? '/' : `${root}/`)) return;
    const way: string[] = [];
    for (let d = folderOf(selected); d.length > root.length; d = folderOf(d)) way.push(d);
    if (!way.length) return;
    setOpen((o) => new Set([...o, ...way]));
    way.forEach((d) => void load(d));
  }, [selected, root, load]);

  // Whatever changes files says so; folders that are visible are then read again.
  const wait = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEvent('file.*', (e) => {
    const p = typeof e.data['path'] === 'string' ? e.data['path'] : '';
    if (p && !p.startsWith(root)) return;
    clearTimeout(wait.current);
    wait.current = setTimeout(() => open.forEach((d) => void load(d)), 300);
  });
  useEffect(() => () => clearTimeout(wait.current), []);

  const kinds = useMemo(() => new Map(Object.entries(read).flatMap(([d, l]) => l.map((e) => [join(d, e.name), e] as const))), [read]);
  const nodes = useMemo(() => {
    const make = (dir: string): TreeNode[] => [
      ...(read[dir] ?? []).map((e): TreeNode => {
        const path = join(dir, e.name);
        return {
          id: path, label: shown(e.name), icon: e.folder ? (open.has(path) ? FolderOpen : Folder) : e.link ? FileSymlink : File,
          children: e.folder ? (read[path] ? make(path) : 'later') : undefined,
          mark: e.heavy ? <span className="text-small text-soft">{t('tree.heavy')}</span> : undefined,
        };
      }),
      ...(more[dir] ? [{ id: `${dir}\0more`, label: t('tree.more', { count: more[dir] }) }] : []),
    ];
    return make(root);
  }, [read, more, root, open, t]);

  const expand = (id: string, on: boolean) => {
    setOpen((o) => {
      const n = new Set(o);
      if (on) n.add(id);
      else n.delete(id);
      return n;
    });
    if (on) void load(id);
  };
  const act = (id: string) => {
    const e = kinds.get(id);
    if (e?.folder) expand(id, !open.has(id));
    else if (e?.special) notify({ text: t('tree.special') });
    else if (e) onOpen(id);
  };
  const menu = (id: string): MenuItem[] => {
    const e = kinds.get(id);
    if (!e) return [];
    const dir = e.folder ? id : folderOf(id);
    return [
      ...(e.folder ? [] : [{ label: t('tree.open'), icon: FolderOpen, run: () => act(id) }]),
      ...(onNew ? [{ label: t('menu.new'), icon: FilePlus2, run: () => onNew(dir) }] : []),
      ...(can('terminal.use') ? [{ label: t('tree.terminal'), icon: SquareTerminal, run: () => openApp('terminal', { folder: dir }) }] : []),
      { label: t('tree.copy'), icon: Copy, run: () => copyText(shown(id)) },
    ];
  };
  if (fault) return <div className="p-2"><FaultNotice fault={fault} retry={() => load(root)} /></div>;
  return (
    <div className="flex h-full flex-col">
      <h2 className="truncate border-b border-line px-3 py-1.5 text-small font-semibold" title={shown(root)}>{baseName(root)}</h2>
      {/* One click opens, as in every editor. The arrow keys only move; the keyboard opens with Enter. */}
      <div className="min-h-0 flex-1" onDoubleClickCapture={(e) => e.stopPropagation()} onClick={(e) => {
        const id = (e.target as HTMLElement).closest<HTMLElement>('[role=treeitem]')?.dataset['id'];
        if (id && e.detail < 2) act(id);
      }}>
        {read[root]?.length === 0 ? <p className="p-3 text-soft">{t('tree.empty')}</p>
          : <Tree label={t('tree.label')} nodes={nodes} expanded={open} onExpand={expand} selected={selected} onOpen={act} menu={menu} />}
      </div>
    </div>
  );
}
