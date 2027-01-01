import { CircleAlert, CircleCheck, Info, ListChecks, TriangleAlert, Wand } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { Badge, Button, Checkbox, Empty, Notice, Select, type MenuItem, type TreeNode } from '@/ui';
import { ClickTree } from './ClickTree.tsx';
import type { Shown } from './problems.ts';
import { shown } from './types.ts';

export interface CheckState { busy: boolean; ran?: string[]; missing?: string[]; failed?: { tool: string; said: string }[]; partial?: boolean }
const icons = { error: CircleAlert, warning: TriangleAlert, info: Info };

/** Everything that is known to be wrong in the project, from all sources, in one list (EDT-07). */
export function ProblemsPanel({ list, check, file, trusted, head, onCheck, onInstall, onOpen, onFix }: {
  list: Shown[]; check: CheckState; file: string | null; trusted: boolean; head?: ReactNode;
  onCheck: (all: boolean) => void; onInstall?: () => void; onOpen: (p: Shown) => void; onFix?: (p: Shown) => void;
}) {
  const t = useT('edt');
  const [errors, setErrors] = useState(false);
  const [source, setSource] = useState('');
  const [fresh, setFresh] = useState(false);
  const [closed, setClosed] = useState<ReadonlySet<string>>(new Set());
  const sources = useMemo(() => [...new Set(list.flatMap((p) => p.sources))].sort(), [list]);
  const some = useMemo(() => list.filter((p) => (!errors || p.severity === 'error') && (!source || p.sources.includes(source)) && (!fresh || !p.before)), [list, errors, source, fresh]);
  const byId = useMemo(() => new Map(some.map((p) => [p.id, p])), [some]);
  const nodes = useMemo(() => {
    const files = new Map<string, Shown[]>();
    for (const p of some) files.set(p.path, [...(files.get(p.path) ?? []), p]);
    return [...files].map(([path, l]): TreeNode => ({
      id: `\0${path}`, label: path ? shown(path) : t('problems.project'), mark: <span className="text-small text-soft">{l.length}</span>,
      children: l.slice(0, 1000).map((p): TreeNode => ({
        id: p.id, icon: icons[p.severity], label: t('problems.entry', { severity: t(`problems.${p.severity}`), message: shown(p.message), line: p.line, source: p.sources.join(', ') }),
        content: <span className={p.faded ? 'text-soft' : undefined}><span className="text-soft">{p.line} </span>{shown(p.message)} <span className="text-small text-soft">{p.sources.join(', ')}{p.code && ` ${p.code}`}</span></span>,
        mark: <>{p.faded && <Badge>{t('problems.faded')}</Badge>}{p.before && <Badge>{t('problems.before')}</Badge>}</>,
      })),
    }));
  }, [some, t]);
  const expanded = useMemo(() => new Set(nodes.map((n) => n.id).filter((i) => !closed.has(i))), [nodes, closed]);
  const fold = (id: string, on: boolean) => setClosed((o) => { const n = new Set(o); if (on) n.delete(id); else n.add(id); return n; });
  const open = (id: string) => {
    const p = byId.get(id);
    if (p) onOpen(p);
    else fold(id, closed.has(id));
  };
  const menu = (id: string): MenuItem[] => {
    const p = byId.get(id);
    return p ? [{ label: t('problems.open'), run: () => onOpen(p) }, ...(p.fix && onFix && !p.faded ? [{ label: t('problems.fix'), icon: Wand, run: () => onFix(p) }] : [])] : [];
  };
  const count = list.filter((p) => p.severity === 'error').length;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line px-2 py-1">
        <span role="status" className="text-small">{t('problems.count', { errors: count, others: list.length - count })}</span>
        <Checkbox label={t('problems.onlyErrors')} checked={errors} onChange={setErrors} />
        {list.some((p) => p.before) && <Checkbox label={t('problems.onlyNew')} checked={fresh} onChange={setFresh} />}
        {sources.length > 1 && <Select small label={t('problems.source')} value={source} onChange={setSource} options={[{ value: '', label: t('problems.allSources') }, ...sources.map((s) => ({ value: s, label: s }))]} />}
        <span className="flex-1" />
        {trusted && file && <Button small busy={check.busy} onClick={() => onCheck(false)}>{t('problems.checkFile')}</Button>}
        {trusted && <Button small icon={ListChecks} busy={check.busy} onClick={() => onCheck(true)}>{t('problems.checkAll')}</Button>}
      </div>
      <div className="flex max-h-[50%] shrink-0 flex-col gap-2 overflow-y-auto px-2 empty:hidden">
        {head}
        {!!check.missing?.length && <div className="pt-2"><Notice tone="warning" title={t('problems.missing')} action={onInstall ? { label: t('problems.install'), run: onInstall } : undefined}>{t('problems.missingBody', { names: format.list(check.missing) })}</Notice></div>}
        {check.failed?.map((f) => <div key={f.tool} className="pt-2"><Notice tone="warning" title={t('problems.failed', { name: f.tool })}><span className="whitespace-pre-wrap font-mono text-small">{shown(f.said.slice(0, 1000)).replaceAll('\ufffd', '\n')}</span></Notice></div>)}
        {check.partial && <p className="pt-1 text-small text-soft">{t('problems.partial')}</p>}
      </div>
      <div className="min-h-0 flex-1 overflow-auto">
        {nodes.length ? <ClickTree label={t('problems.title')} nodes={nodes} expanded={expanded} onExpand={fold} onOpen={open} menu={menu} />
          : <Empty icon={CircleCheck} title={list.length ? t('problems.filtered') : t('problems.none')} body={list.length ? undefined : check.ran?.length ? t('problems.looked', { names: format.list(check.ran) }) : t('problems.noneBody')} />}
      </div>
    </div>
  );
}
