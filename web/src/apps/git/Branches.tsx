import { GitBranch, GitMerge, GitPullRequestArrow, Pencil, Plus, Trash2, FolderPlus, FolderMinus } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useAction, useWindow, useWish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Badge, Button, Checkbox, Choice, Combobox, Dialog, Field, Form, Notice, Page, SearchInput, Table, TextInput, Time, Toolbar, View, type MenuItem } from '@/ui';
import { CombineDialog } from './Combine.tsx';
import type { Branch, Branches, Compared, Status, Where } from './types.ts';

/** What went wrong on the way to another branch, with the step that helps. */
function ServeNotice({ fault, where, branch, anyway, onClose }: { fault: Fault; where: Where; branch: string; anyway: () => unknown; onClose: () => void }) {
  const t = useT('git');
  const copy = useCopy(where, onClose);
  const names = (fault.data?.['programs'] ?? []) as string[];
  const files = (fault.data?.['files'] ?? []) as string[];
  const dir = fault.data?.['dir'];
  return (
    <Notice tone="warning" title={fault.message} onClose={onClose}
      action={fault.code === 'GIT-06-E2' ? { label: t('branch.copy'), run: () => copy.run({ ...where, branch }) } : typeof dir === 'string' ? { label: t('branch.openCopy'), run: () => openApp('git', { dir }) } : undefined}>
      <p>{fault.code === 'GIT-06-E2' ? t('branch.serves', { names: names.map(display).join(', ') }) : fault.next}</p>
      {files.length > 0 && <ul className="mt-1 list-disc ps-5 font-mono">{files.slice(0, 10).map((f) => <li key={f}>{display(f)}</li>)}</ul>}
      {fault.code === 'GIT-06-E2' && <Button small onClick={anyway}>{t('branch.anyway')}</Button>}
      {copy.fault && <p>{copy.fault.message}</p>}
    </Notice>
  );
}

function useCopy(where: Where, done: () => void) {
  const t = useT('git');
  return useAction<Where & { branch: string; new?: boolean; from?: string }, { dir: string }>('git.copies.create', {
    faults: 'inline', invalidate: 'git.branches', done: (o) => t('branch.copied', { folder: display(o.dir) }), onDone: (o) => { done(); openApp('git', { dir: o.dir }); },
    undo: (o) => ({ action: 'git.copies.remove', input: { ...where, copy: o.dir } }),
  });
}

const refresh = ['git.status', 'git.branches', 'git.history', 'git.points', 'git.asides', 'git.diff'];

export function BranchesTab({ where, status }: { where: Where; status?: Status }) {
  const t = useT('git');
  const { params, setParams } = useWindow();
  const search = String(params.search ?? '');
  const list = useWish<Branches>('git.branches', { ...where, search }, { on: 'git.*', keep: true });
  const [making, setMaking] = useState<string>();
  const [going, setGoing] = useState<string>();
  const [renaming, setRenaming] = useState<string>();
  const [combining, setCombining] = useState<string>();
  const [comparing, setComparing] = useState<string>();
  const [tidy, setTidy] = useState(false);
  const copy = useCopy(where, () => undefined);
  const noCopy = useAction<Where & { copy: string }>('git.copies.remove', { invalidate: 'git.branches', done: () => t('branch.copyGone') });
  const drop = useDrop(where);
  const menu = ([b]: Branch[]): MenuItem[] => (!b ? [] : [
    ...(b.current ? [] : [{ label: t('branch.switch'), icon: GitBranch, run: () => setGoing(b.name) }, { label: t('branch.combine', { into: display(list.data?.current ?? '') }), icon: GitMerge, run: () => setCombining(b.name) }]),
    { label: t('branch.compare'), icon: GitPullRequestArrow, run: () => setComparing(b.name) },
    { label: t('branch.newFrom'), icon: Plus, run: () => setMaking(b.name) },
    ...(b.copy ? [{ label: t('branch.openCopy'), icon: FolderPlus, run: () => openApp('git', { dir: b.copy }) }, { label: t('branch.dropCopy'), icon: FolderMinus, run: () => noCopy.run({ ...where, copy: b.copy! }) }]
      : b.current ? [] : [{ label: t('branch.copy'), icon: FolderPlus, run: () => copy.run({ ...where, branch: b.name }) }]),
    ...(b.there ? [] : [{ label: t('branch.rename'), icon: Pencil, run: () => setRenaming(b.name) }]),
    ...(b.there || b.current || b.copy ? [] : [{ label: t('branch.remove'), icon: Trash2, danger: true, run: () => drop.run({ ...where, branches: [b.name] }) }]),
  ]);
  return (
    <Page toolbar={
      <Toolbar label={t('tab.branches')}>
        <SearchInput label={t('branch.search')} value={search} onChange={(v) => setParams({ search: v }, { replace: true })} />
        <Toolbar.Space />
        {!!list.data?.merged.length && <Button onClick={() => setTidy(true)}>{t('branch.tidy', { count: list.data.merged.length })}</Button>}
        <Button icon={Plus} variant="primary" onClick={() => setMaking('')}>{t('branch.new')}</Button>
      </Toolbar>}>
      {copy.fault && <div className="p-2"><Notice tone="danger" title={copy.fault.message} onClose={copy.clear}>{copy.fault.next}</Notice></div>}
      <View state={list} isEmpty={(l) => l.branches.length === 0} search={search ? { text: search, clear: () => setParams({ search: undefined }) } : undefined} empty={{ icon: GitBranch, title: t('branch.empty'), body: t('branch.emptyBody') }}
        tooMuch={list.data && list.data.total > list.data.branches.length ? { shown: list.data.branches.length, total: list.data.total, hint: t('branch.many') } : null}>
        {(l) => <Table label={t('tab.branches')} rows={l.branches} rowKey={(b) => `${b.there ? 'r' : 'l'} ${b.name}`} fileName={false} sortedByServer menu={menu} onOpen={(b) => (b.current ? setComparing(b.name) : setGoing(b.name))}
          columns={[
            { id: 'name', header: t('branch.name'), value: (b) => display(b.name), sortable: false, cell: (b) => (
              <span className="flex min-w-0 items-center gap-2"><span className="truncate" title={display(b.name)}>{display(b.name)}</span>
                {b.current && <Badge tone="success">{t('branch.current')}</Badge>}{b.main && <Badge>{t('branch.main')}</Badge>}{b.there && <Badge tone="info">{t('branch.there')}</Badge>}{b.merged && !b.main && !b.current && <Badge>{t('branch.merged')}</Badge>}{b.copy && <Badge>{t('branch.hasCopy')}</Badge>}</span>
            ) },
            { id: 'diff', header: t('branch.difference'), value: (b) => (b.main || !b.counted ? '' : t('branch.distance', { ahead: b.ahead, behind: b.behind })), sortable: false, width: 170, hideBelow: 560 },
            { id: 'at', header: t('history.at'), value: (b) => b.at, cell: (b) => <Time at={b.at} />, sortable: false, width: 120 },
            { id: 'author', header: t('history.author'), value: (b) => display(b.author), sortable: false, width: 130, hideBelow: 700 },
          ]} />}
      </View>
      {making !== undefined && <NewBranch where={where} from={making} main={list.data?.main ?? ''} current={list.data?.current ?? ''} names={list.data?.branches.map((b) => b.name) ?? []} onClose={() => setMaking(undefined)} />}
      {going && <SwitchDialog where={where} branch={going} unsaved={status?.total ?? 0} onClose={() => setGoing(undefined)} />}
      {renaming && <Rename where={where} branch={renaming} onClose={() => setRenaming(undefined)} />}
      {combining && <CombineDialog where={where} branch={combining} onClose={() => setCombining(undefined)} />}
      {comparing && <Compare where={where} branch={comparing} onClose={() => setComparing(undefined)} />}
      {tidy && list.data && <Tidy where={where} names={list.data.merged} onClose={() => setTidy(false)} />}
    </Page>
  );
}

function useDrop(where: Where, onDone?: () => void) {
  const t = useT('git');
  return useAction<Where & { branches: string[] }, { points: string[] }>('git.branches.remove', {
    invalidate: refresh, done: (_, i) => t('branch.removed', { count: i.branches.length }), onDone,
    undo: (o) => (o.points.length === 1 ? { action: 'git.restore', input: { ...where, point: o.points[0] } } : null),
  });
}

interface Switched { before: string; branch: string; aside?: string; waiting: number; lists: string[] }

function useSwitch(where: Where, done: () => void) {
  const t = useT('git');
  return useAction<Record<string, unknown>, Switched>('git.branches.switch', {
    faults: 'inline', invalidate: refresh, onDone: done,
    done: (o) => [t('branch.switched', { branch: display(o.branch) }), o.aside && t('branch.putAside'), o.waiting > 0 && t('branch.waiting', { count: o.waiting }), o.lists.length > 0 && t('branch.lists')].filter(Boolean).join(' '),
    undo: (o) => (o.before ? { action: 'git.branches.switch', input: { ...where, branch: o.before } } : null),
  });
}

const ways = ['aside', 'take'] as const;

function Unsaved({ count, value, onChange }: { count: number; value: string; onChange: (v: 'aside' | 'take') => void }) {
  const t = useT('git');
  return count ? <Choice label={t('branch.unsaved', { count })} value={value as 'aside'} onChange={onChange} options={ways.map((v) => ({ value: v, label: t(`branch.ways.${v}`), hint: t(`branch.waysHint.${v}`) }))} /> : null;
}

export function SwitchDialog({ where, branch, from, unsaved, onClose }: { where: Where; branch: string; /** Makes the branch at this commit. */ from?: string; unsaved: number; onClose: () => void }) {
  const t = useT('git');
  const [way, setWay] = useState<'aside' | 'take'>('aside');
  const go = useSwitch(where, onClose);
  const send = (anyway?: boolean) => go.run({ ...where, branch, ...(from && { new: true, from }), changes: way, ...(anyway && { anyway }) });
  return (
    <Dialog open onClose={onClose} title={t('branch.switchTo', { branch: display(branch) })} description={t(from ? 'history.lookBody' : 'branch.switchBody')}>
      <Form submit={t('branch.switch')} busy={go.busy} onCancel={onClose} onSubmit={() => send()}>
        {go.fault && <ServeNotice fault={go.fault} where={where} branch={branch} anyway={() => send(true)} onClose={go.clear} />}
        <Unsaved count={unsaved} value={way} onChange={setWay} />
      </Form>
    </Dialog>
  );
}

function NewBranch({ where, from, main, current, names, onClose }: { where: Where; from: string; main: string; current: string; names: string[]; onClose: () => void }) {
  const t = useT('git');
  const [name, setName] = useState('');
  const [base, setBase] = useState(from);
  const [apart, setApart] = useState(false);
  const go = useSwitch(where, onClose);
  const copy = useCopy(where, onClose);
  const fault = go.fault ?? copy.fault;
  const send = (anyway?: boolean) => {
    const input = { ...where, branch: name.trim(), new: true, ...(base && { from: base }) };
    return apart ? copy.run(input) : go.run({ ...input, changes: base && base !== current ? 'aside' : 'take', ...(anyway && { anyway }) });
  };
  const wrong = fault?.code === 'GIT-06-E1' || fault?.code === 'GIT-BRANCH-EXISTS';
  const better = wrong ? String(fault.data?.['suggestion'] ?? '') : '';
  return (
    <Dialog open onClose={onClose} title={t('branch.new')} description={t('branch.newBody')}>
      <Form submit={t('branch.create')} busy={go.busy || copy.busy} onCancel={onClose} onSubmit={() => send()}>
        {fault && !wrong && <ServeNotice fault={fault} where={where} branch={name.trim()} anyway={() => send(true)} onClose={() => { go.clear(); copy.clear(); }} />}
        <Field label={t('branch.name')} hint={t('branch.nameHint')} required error={wrong ? fault.message : undefined}><TextInput mono autoFocus value={name} onChange={setName} /></Field>
        {better && <Button small onClick={() => setName(better)}>{t('branch.take', { name: better })}</Button>}
        <Field label={t('branch.from')} hint={t('branch.fromHint', { current: display(current), main: display(main) })}><Combobox mono value={base} onChange={setBase} options={names.map((n) => ({ value: n, label: display(n) }))} /></Field>
        <Checkbox checked={apart} onChange={setApart} label={t('branch.apart')} hint={t('branch.apartHint')} />
      </Form>
    </Dialog>
  );
}

function Rename({ where, branch, onClose }: { where: Where; branch: string; onClose: () => void }) {
  const t = useT('git');
  const [name, setName] = useState(branch);
  const go = useAction<Where & { branch: string; name: string }>('git.branches.rename', { faults: 'inline', invalidate: refresh, onDone: onClose, done: (_, i) => t('branch.renamed', { name: display(i.name) }), undo: (_, i) => ({ action: 'git.branches.rename', input: { ...where, branch: i.name, name: i.branch } }) });
  return (
    <Dialog open onClose={onClose} title={t('branch.renameTitle', { branch: display(branch) })} description={t('branch.renameBody')}>
      <Form submit={t('branch.rename')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ ...where, branch, name: name.trim() })}>
        <Field label={t('branch.name')} required><TextInput mono autoFocus value={name} onChange={setName} /></Field>
      </Form>
    </Dialog>
  );
}

function Tidy({ where, names, onClose }: { where: Where; names: string[]; onClose: () => void }) {
  const t = useT('git');
  const [off, setOff] = useState<string[]>([]);
  const go = useDrop(where, onClose);
  const chosen = names.filter((n) => !off.includes(n));
  return (
    <Dialog open onClose={onClose} title={t('branch.tidyTitle')} description={t('branch.tidyBody')}>
      <Form submit={t('branch.tidy', { count: chosen.length })} danger busy={go.busy} disabledReason={chosen.length ? undefined : t('branch.tidyNone')} onCancel={onClose} onSubmit={() => go.run({ ...where, branches: chosen })}>
        <ul className="flex max-h-80 flex-col gap-1 overflow-auto">{names.map((n) => <li key={n}><Checkbox checked={!off.includes(n)} onChange={(on) => setOff((l) => (on ? l.filter((x) => x !== n) : [...l, n]))} label={display(n)} /></li>)}</ul>
      </Form>
    </Dialog>
  );
}

function Compare({ where, branch, onClose }: { where: Where; branch: string; onClose: () => void }) {
  const t = useT('git');
  const c = useWish<Compared>('git.branches.compare', { ...where, branch });
  return (
    <Dialog open size="large" onClose={onClose} title={display(branch)}>
      <View state={c} skeleton="text">
        {(x) => (
          <div className="flex flex-col gap-4">
            <p>{t('branch.comparedWith', { with: display(x.with), ahead: x.ahead, behind: x.behind })}</p>
            {x.mine.length > 0 && <div><h3 className="mb-1 font-semibold">{t('branch.onlyHere')}</h3><ul>{x.mine.map((k) => <li key={k.id} className="truncate"><span className="font-mono text-small text-soft">{k.short}</span> {display(k.subject)}</li>)}</ul></div>}
            {x.files.length > 0 && <div><h3 className="mb-1 font-semibold">{t('branch.files')}</h3><ul className="max-h-80 overflow-auto">{x.files.map((f) => <li key={f.path} className="flex items-center gap-2 py-0.5"><Badge>{t(`kind.${f.kind}`)}</Badge><span className="[overflow-wrap:anywhere]">{display(f.path)}</span></li>)}</ul></div>}
            {can('apps.manage') && where.project && <p className="text-small text-soft">{t('branch.preview')}</p>}
          </div>
        )}
      </View>
    </Dialog>
  );
}
