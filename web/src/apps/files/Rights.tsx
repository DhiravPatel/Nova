import { ShieldAlert, Undo2 } from 'lucide-react';
import { useState } from 'react';
import { useT, type T } from '@/i18n';
import { can, format, useAction, useWish, type Job } from '@/sdk';
import { Button, Checkbox, Combobox, Dialog, Disclosure, FaultNotice, Field, Form, Notice, PlainTable, Segmented, TextInput, View } from '@/ui';
import { baseOf, display } from './names.ts';
import type { Access, Advice, Bits, Owners, Properties, RightsIn, RightsPlan } from './types.ts';
import { name, watch } from './work.tsx';

/** Chosen bits: `mask` says which ones the person touched. Everything else stays as it is on each item. */
export interface Touched { mode: number; mask: number }
const none: Touched = { mode: 0, mask: 0 };
const who = ['owner', 'group', 'others'] as const;
const what = ['read', 'change', 'run'] as const;
const bitOf = (w: number, a: number) => 1 << ((2 - w) * 3 + (2 - a));
const octal = (n: number) => n.toString(8).padStart(4, '0');
const wire = (x: Touched): Bits | undefined => (x.mask ? { mode: octal(x.mode), mask: octal(x.mask) } : undefined);
const parse = (b?: Bits): Touched => (b ? { mode: parseInt(b.mode, 8), mask: parseInt(b.mask, 8) } : none);

/** What the three groups of bits mean, in one sentence for each group. */
function sentences(t: T, p: Properties): string {
  const m = parseInt(p.mode, 8);
  const folder = p.kind === 'folder';
  const can3 = (w: number) => what.filter((_, a) => m & bitOf(w, a)).map((a) => t(`rights.verb.${folder ? 'folder' : 'file'}.${a}`));
  const say = (k: string, l: string[], v: Record<string, string>) => t(l.length ? `rights.say.${k}` : `rights.say.${k}None`, { ...v, what: format.list(l) });
  return [say('owner', can3(0), { owner: p.owner }), say('group', can3(1), { group: p.group }), say('others', can3(2), {})].join(' ');
}

/** Who may read, change and run (FIL-11): first words and purposes, then the single rights. */
export function RightsDialog({ paths: first, onClose }: { paths: string[]; onClose: () => void }) {
  const t = useT('fil');
  // The advice can lead to the folder above that is in the way.
  const [paths, setPaths] = useState(first);
  return <Chosen key={paths.join('\n')} paths={paths} onClose={onClose} visit={(p) => setPaths([p])} back={paths === first ? undefined : () => setPaths(first)} t={t} />;
}

function Chosen({ paths, onClose, visit, back, t }: { paths: string[]; onClose: () => void; visit: (path: string) => void; back?: () => void; t: T }) {
  const facts = useWish<Properties>('files.stat', { path: paths[0] });
  const owners = useWish<Owners>('files.owners', {}, { keep: true });
  const [inside, setInside] = useState(false);
  const [owner, setOwner] = useState('');
  const [group, setGroup] = useState('');
  const [file, setFile] = useState(none);
  const [folder, setFolder] = useState(none);
  const [everybody, setEverybody] = useState(false);
  const [account, setAccount] = useState('');
  const f = facts.data;
  const one = paths.length === 1;
  const isFolder = f?.kind === 'folder';
  const wanted: RightsIn = {
    paths, ...(inside ? { inside } : {}), ...(owner && owner !== f?.owner ? { owner } : {}), ...(group && group !== f?.group ? { group } : {}),
    ...(wire(file) && (!isFolder || inside || !one) ? { file: wire(file) } : {}), ...(wire(folder) && (isFolder || !one) ? { folder: wire(folder) } : {}), ...(everybody ? { everybody } : {}),
  };
  const known = owners.data?.accounts.includes(account) ? account : undefined;
  const plan = useWish<RightsPlan>('files.rights.plan', { ...wanted, ...(known ? { account: known } : {}) }, { keep: true });
  const p = plan.data;
  const something = !!(wanted.owner || wanted.group || wanted.file || wanted.folder);
  const mine = p?.myGroups ?? owners.data?.myGroups ?? [];
  const raised = !!wanted.owner || !!p?.foreign || (!!wanted.group && !mine.includes(wanted.group));
  const allowed = !raised || can('files.elevated');
  const count = (p?.files ?? 0) + (p?.folders ?? 0);
  const words = (i: RightsIn) => ({
    title: i.paths.length === 1 ? t('rights.askTitle', { name: name(i.paths[0]!) }) : t('rights.askTitleMany', { count: i.paths.length }),
    body: t('rights.askBody', { count }), verb: t('rights.submit'), keep: t('rights.keep'),
  });
  const done = { faults: 'inline' as const, ask: words, onDone: (j: Job) => { watch(j); onClose(); } };
  const own = useAction<RightsIn, Job>('files.rights', done);
  const lifted = useAction<RightsIn, Job>('files.rights.raised', done);
  const go = raised ? lifted : own;
  const use = (a: Advice) => {
    setFile(parse(a.file));
    setFolder(parse(a.folder));
    if (a.group) setGroup(a.group);
    if (isFolder) setInside(true);
    setEverybody(false);
  };
  const open = !!p?.everybody;
  return (
    <Dialog open sticky={something} onClose={onClose} size="large" title={one ? t('rights.title', { name: name(paths[0]!) }) : t('rights.titleMany', { count: paths.length })}>
      <View state={facts} skeleton="text">
        {(x) => (
          <Form submit={t(raised ? 'rights.submitRaised' : 'rights.submit')} busy={go.busy} fault={go.fault} onCancel={onClose}
            disabledReason={!something ? t('rights.nothing') : plan.fault ? plan.fault.message : open && !everybody ? t('rights.confirmFirst') : !allowed ? t('rights.notRaised') : undefined}
            onSubmit={() => something && allowed && (!open || everybody) && go.run(wanted)}>
            {back && <div><Button small icon={Undo2} onClick={back}>{t('rights.back')}</Button></div>}
            <p>{one ? sentences(t, x) : t('rights.several')}</p>
            {x.lists.length > 0 && <Notice tone="info" title={t('rights.lists')}><ul className="font-mono text-small">{x.lists.map((l) => <li key={l}>{l}</li>)}</ul></Notice>}
            {plan.fault && <FaultNotice fault={plan.fault} />}

            <section aria-label={t('rights.purpose')} className="flex flex-col gap-2">
              <h3 className="font-semibold">{t('rights.purpose')}</h3>
              {p && <ul className="divide-y divide-line rounded-md border border-line">{p.access.map((a) => <Who key={a.account} a={a} advice={p.advice.filter((v) => v.account === a.account)} use={use} visit={visit} t={t} />)}</ul>}
              <Field label={t('rights.another')} hint={t('rights.anotherHint')}><Combobox value={account} onChange={setAccount} options={(owners.data?.accounts ?? []).map((a) => ({ value: a, label: a }))} /></Field>
            </section>

            {(isFolder || !one) && <Segmented label={t('rights.reach')} value={inside ? 'all' : 'this'} onChange={(v) => setInside(v === 'all')} options={[{ value: 'this', label: t('rights.this') }, { value: 'all', label: t('rights.all') }]} />}
            <Disclosure title={t('rights.single')} open={something}>
              <div className="flex flex-col gap-4 pt-2">
                <div className="grid gap-3 @md:grid-cols-2">
                  <Field label={t('owner')} hint={t('rights.ownerHint')}><Combobox strict value={owner || x.owner} onChange={setOwner} options={(owners.data?.accounts ?? []).map((a) => ({ value: a, label: a }))} /></Field>
                  <Field label={t('rights.group')}><Combobox strict value={group || x.group} onChange={setGroup} options={(owners.data?.groups ?? []).map((a) => ({ value: a, label: a, hint: mine.includes(a) ? t('rights.yourGroup') : undefined }))} /></Field>
                </div>
                {(isFolder || !one) && <Matrix folder title={t('rights.folders')} base={one ? parseInt(x.mode, 8) : null} value={folder} onChange={(v) => { setFolder(v); setEverybody(false); }} t={t} />}
                {(!isFolder || inside || !one) && <Matrix title={t('rights.files')} base={one && !isFolder ? parseInt(x.mode, 8) : null} value={file} onChange={(v) => { setFile(v); setEverybody(false); }} t={t} />}
              </div>
            </Disclosure>

            {open && (
              <Notice tone="danger" title={t('rights.everybody')} action={{ label: t('rights.narrower'), run: () => { setFile(narrow); setFolder(narrow); setEverybody(false); } }}>
                <div className="mt-2"><Checkbox label={t('rights.everybodyYes')} checked={everybody} onChange={setEverybody} /></div>
              </Notice>
            )}
            {!!p?.keys.length && <Notice tone="warning" title={t('rights.keys', { count: p.keys.length })}>{format.list(p.keys.slice(0, 5).map((k) => display(baseOf(k))))}</Notice>}
            {something && p && !plan.fault && <p role="status">{t(p.partial ? 'rights.atLeast' : 'rights.count', { files: p.files, folders: p.folders })}</p>}
            {something && raised && <Notice tone={allowed ? 'warning' : 'danger'} title={t('rights.raised', { count: p?.foreign ?? 0 })}>{t(allowed ? 'rights.raisedNote' : 'rights.notRaised')}</Notice>}
          </Form>
        )}
      </View>
    </Dialog>
  );
}

/** The group may do what everybody was about to. */
const narrow = (v: Touched): Touched => {
  if (!(v.mode & 0o002)) return v;
  const others = v.mode & 7;
  return { mode: (v.mode & ~0o007) | (others << 3), mask: v.mask | 0o077 };
};

function Who({ a, advice, use, visit, t }: { a: Access; advice: Advice[]; use: (a: Advice) => void; visit: (p: string) => void; t: T }) {
  const verbs = what.filter((v) => a[v]).map((v) => t(`rights.verb.file.${v}`));
  const blocked = advice.find((v) => v.blocked);
  return (
    <li className="flex flex-wrap items-center gap-x-3 gap-y-1 px-3 py-2">
      <div className="min-w-44 flex-1">
        <p><span className="font-semibold">{a.webServer ? t('rights.webServer', { account: a.account }) : a.account}</span> {a.blocked ? t('rights.blocked', { folder: display(a.blocked) }) : verbs.length ? t('rights.may', { what: format.list(verbs) }) : t('rights.mayNothing')}</p>
        {blocked?.blocked && <Button small variant="quiet" icon={ShieldAlert} onClick={() => visit(blocked.blocked!)}>{t('rights.openAbove', { folder: display(baseOf(blocked.blocked)) })}</Button>}
      </div>
      {advice.filter((v) => !v.already && (v.file || v.folder)).map((v) => (
        <div key={v.purpose} className="flex flex-col">
          <Button small onClick={() => use(v)}>{t(`rights.make.${v.purpose}`, { account: v.account })}</Button>
          {v.instead && <span className="text-small text-warning">{t('rights.instead', { group: v.instead })}</span>}
        </div>
      ))}
    </li>
  );
}

function Matrix({ title, folder, base, value: v, onChange, t }: { title: string; folder?: boolean; base: number | null; value: Touched; onChange: (v: Touched) => void; t: T }) {
  const now = base === null ? null : (base & 0o777 & ~v.mask) | (v.mode & 0o777);
  const shown = now ?? ((v.mask & 0o777) === 0o777 ? v.mode & 0o777 : null);
  const [text, setText] = useState<string | null>(null);
  const kind = folder ? 'folder' : 'file';
  return (
    <div role="group" aria-label={title} className="flex flex-col gap-1">
      <h4 className="font-semibold">{title}</h4>
      <PlainTable label={title} head={[t('rights.account'), ...what.map((a) => t(`rights.head.${kind}.${a}`))]} rows={who.map((w, i) => ({ key: w, cells: [t(`rights.who.${w}`), ...what.map((a, j) => {
        const bit = bitOf(i, j);
        const on = v.mask & bit ? !!(v.mode & bit) : base === null ? 'mixed' : !!(base & bit);
        return <Checkbox key={a} bare label={`${t(`rights.who.${w}`)}: ${t(`rights.head.${kind}.${a}`)}`} checked={on} onChange={(c) => { setText(null); onChange({ mode: c ? v.mode | bit : v.mode & ~bit, mask: v.mask | bit }); }} />;
      })] }))} />
      <div className="flex items-center gap-2"><span className="text-soft">{t('rights.number')}</span>
        <div className="w-24"><TextInput mono inputMode="numeric" maxLength={3} label={`${title}: ${t('rights.number')}`} value={text ?? (shown === null ? '' : shown.toString(8).padStart(3, '0'))} onChange={(s) => { setText(s); if (/^[0-7]{3}$/.test(s)) { onChange({ mode: parseInt(s, 8), mask: 0o777 }); setText(null); } }} /></div>
        {shown === null && <span className="text-small text-soft">{t('rights.different')}</span>}
      </div>
    </div>
  );
}
