import type { MenuItem, TreeNode } from '@/ui';
import { Tree } from '@/ui';

/** A list in which one click opens, as in every editor. The arrow keys only move; the keyboard opens with Enter. */
export function ClickTree(p: { nodes: TreeNode[]; label: string; expanded: ReadonlySet<string>; onExpand: (id: string, open: boolean) => void; selected?: string | null; onOpen: (id: string) => void; onCheck?: (id: string) => void; menu?: (id: string) => MenuItem[] }) {
  return (
    <div className="h-full min-h-0" onDoubleClickCapture={(e) => e.stopPropagation()} onClick={(e) => {
      const el = e.target as HTMLElement;
      const id = el.closest<HTMLElement>('[role=treeitem]')?.dataset['id'];
      if (id && e.detail < 2 && !el.closest('[data-check]')) p.onOpen(id);
    }}>
      <Tree {...p} />
    </div>
  );
}
