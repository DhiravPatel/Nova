import { ArrowUpFromLine, FolderOpen, HardDrive, Plus, Unplug } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, openApp, useAction, useRun, type WishState } from '@/sdk';
import { Badge, Button, Choice, Code, Dialog, Field, Form, JobProgress, KeyValue, List, Notice, NumberInput, Section, Select, TextInput } from '@/ui';
import { display } from './areas.ts';
import type { Block, Devices, Grow, Grown, Mounted, Use } from './types.ts';

const files = ['ext4', 'ext3', 'ext2', 'xfs', 'btrfs', 'vfat', 'exfat', 'ntfs'];
const holdsFiles = (b: Block) => files.includes(b.content);
const uses: ('' | Use)[] = ['', 'projects', 'databases', 'containers', 'copies'];
const placeWrong = (p: string) => !!p && (!/^\/(srv|mnt|media|data|opt|var)(\/|$)/.test(p) || /\/\/|\/\.{1,2}(\/|$)|\/$/.test(p));

/** What is connected but has no place. Its own parts stand for a disk that has some. */
const idle = (l: Block[]) => l.filter((b) => !b.mounts.length && !b.system && b.kind !== 'other' && !['used', 'swap', 'lvm', 'raid', 'partitions'].includes(b.content) && !l.some((x) => x.parent === b.name));

export function Unused({ state }: { state: WishState<Devices> }) {
  const t = useT('sto');
  const [open, setOpen] = useState<{ b: Block; how: 'add' | 'mount' } | null>(null);
  const list = idle(state.data?.blocks ?? []);
  const may = can('storage.manage');
  const d = state.data;
  return (
    <>
      {d && list.length > 0 && (
        <Section title={t('unmounted.title')} description={t('unmounted.body')}>
          <List label={t('unmounted.title')} items={list} itemKey={(b) => b.name} render={(b) => {
            const why = b.remote || b.content === 'cluster' ? 'shared' : b.readOnly ? 'readOnly' : b.content === 'empty' ? (b.kind === 'disk' ? '' : 'part') : holdsFiles(b) ? '' : b.content === 'crypt' ? 'crypt' : 'unknown';
            return (
              <div className="flex flex-wrap items-center gap-3">
                <div className="min-w-0 flex-1 basis-56">
                  <p><Code>{b.name}</Code> {t(`kind.${b.media}`)} {b.model} · <span className="tabular-nums">{format.bytes(b.size)}</span>{b.content === 'empty' && <> <Badge tone="success">{t('add.empty')}</Badge></>}</p>
                  <p className="text-soft">{why ? t(`add.why.${why}`) : b.content === 'empty' ? t('add.ready') : t('add.holds', { kind: b.content, label: b.label ? ` “${b.label}”` : '' })}</p>
                </div>
                {!why && <Button small icon={b.content === 'empty' ? Plus : HardDrive} disabledReason={may ? undefined : t('add.noRight')} onClick={() => setOpen({ b, how: b.content === 'empty' ? 'add' : 'mount' })}>{t(b.content === 'empty' ? 'add.do' : 'mount.do', { name: b.name })}</Button>}
              </div>
            );
          }} />
        </Section>
      )}
      {open && d && <Add key={open.b.name} b={open.b} how={open.how} d={d} onClose={() => setOpen(null)} changed={state.retry} />}
    </>
  );
}

/** A new disk, or one with files that only needs a place. */
function Add({ b, how, d, onClose, changed }: { b: Block; how: 'add' | 'mount'; d: Devices; onClose: () => void; changed: () => void }) {
  const t = useT('sto');
  const [use, setUse] = useState<'' | Use>('');
  const [own, setOwn] = useState<string | null>(null);
  const [kind, setKind] = useState(d.kinds[0] ?? 'ext4');
  const [done, setDone] = useState<Mounted | null>(null);
  const place = own ?? d.places[use];
  const facts = [{ name: `${b.name} ${b.model ?? ''}`.trim(), size: format.bytes(b.size) }];
  const run = useRun<object, Mounted>(how === 'add' ? 'disks.add' : 'disks.mount', (o) => { setDone(o); changed(); }, () => (how === 'add'
    ? { title: t('add.askTitle', { name: b.name }), body: t('add.askBody', { size: format.bytes(b.size), kind, place: display(place) }), verb: t('add.do', { name: b.name }), keep: t('add.leave'), losses: facts, danger: true }
    : { title: t('mount.askTitle', { name: b.name }), body: t('mount.askBody', { place: display(place) }), verb: t('mount.do', { name: b.name }), keep: t('add.leave') }));
  const input = { device: b.name, size: b.size, mark: b.mark, place, ...(how === 'add' && { kind, ...(use && { use }) }) };
  if (done) return <Dialog open onClose={onClose} title={t('add.done', { place: display(done.place) })} description={t('add.doneBody')}><After place={done.place} use={use} corrected={done.corrected} onClose={onClose} /></Dialog>;
  const full = run.fault?.code === 'STO-PLACE-FULL';
  return (
    <Dialog open sticky onClose={onClose} title={t(how === 'add' ? 'add.title' : 'mount.title', { name: b.name })} description={t(how === 'add' ? 'add.body' : 'mount.body')}>
      <Form submit={t(how === 'add' ? 'add.do' : 'mount.do', { name: b.name })} busy={run.busy} fault={full ? null : run.fault} onCancel={onClose} cancel={t('add.leave')} onSubmit={() => void run.go(input)}>
        <KeyValue items={[
          { label: t('device'), value: <Code>{b.name}</Code> }, ...(b.model ? [{ label: t('model'), value: b.model }] : []), ...(b.serial ? [{ label: t('add.serial'), value: b.serial }] : []),
          { label: t('size'), value: format.bytes(b.size) }, { label: t('add.content'), value: b.content === 'empty' ? t('add.proof') : t('add.holds', { kind: b.content, label: b.label ? ` “${b.label}”` : '' }) },
        ]} />
        {how === 'add' && <Field label={t('add.use')} hint={t('add.useHint')}><Select value={use} onChange={(v) => { setUse(v as Use); setOwn(null); }} options={uses.map((u) => ({ value: u, label: t(`add.for.${u || 'nothing'}`) }))} /></Field>}
        <Field label={t('add.place')} required hint={t('add.placeHint')} check={() => (placeWrong(place) ? t('add.placeWrong') : null)}><TextInput mono value={place} onChange={setOwn} /></Field>
        {how === 'add' && <Choice label={t('add.kind')} value={kind} onChange={setKind} options={d.kinds.map((k, i) => ({ value: k, label: i ? k : t('add.usual', { kind: k }), hint: t.has(`add.about.${k}`) ? t(`add.about.${k as 'ext4'}`) : undefined }))} />}
        {full && <Notice tone="warning" title={run.fault!.message} action={{ label: t('add.another'), run: () => { setOwn(`${place}-new`); run.clear(); } }}>{t('add.full')}</Notice>}
        {run.job && <JobProgress job={run.job} />}
      </Form>
    </Dialog>
  );
}

/** Moving is offered afterwards, by the part of NOVA that knows how. */
function After({ place, use, corrected, onClose }: { place: string; use: '' | Use; corrected?: boolean; onClose: () => void }) {
  const t = useT('sto');
  return (
    <div className="flex flex-col gap-3">
      {corrected && <Notice title={t('add.corrected')}>{t('add.correctedBody')}</Notice>}
      <p>{t(`add.move.${use || 'nothing'}`)}</p>
      <div className="flex flex-wrap justify-end gap-2">
        {use === 'containers' && can('containers.read') && <Button onClick={() => void openApp('containers')}>{t('add.openContainers')}</Button>}
        {use === 'copies' && can('backups.manage') && <Button onClick={() => void openApp('backups')}>{t('add.openBackups')}</Button>}
        {can('files.read') && <Button icon={FolderOpen} onClick={() => void openApp('files', { path: place, two: true })}>{t('add.openFiles')}</Button>}
        <Button variant="primary" onClick={onClose}>{t('add.close')}</Button>
      </div>
    </div>
  );
}

export function Unmount({ b, changed }: { b: Block; changed: () => void }) {
  const t = useT('sto');
  const place = b.mounts[0]!;
  const act = useAction<{ place: string }>('disks.unmount', {
    onDone: changed, done: () => t('unmount.done', { place: display(place) }),
    ask: () => ({ title: t('unmount.askTitle', { place: display(place) }), body: t('unmount.askBody'), verb: t('unmount.do'), keep: t('unmount.keep') }),
  });
  return <Button small icon={Unplug} busy={act.busy} onClick={() => void act.run({ place })}>{t('unmount.do')}</Button>;
}

// What NOVA does not do itself, each with a way around it.
const known = ['extended', 'table', 'raid', 'crypt', 'filesystem', 'limit'];
function way(g: Grow): 'swap' | 'behind' | 'tool' | 'extended' | 'table' | 'raid' | 'crypt' | 'filesystem' | 'limit' | '' {
  if (g.way) return g.wayKind === 'swap' ? 'swap' : 'behind';
  if (!g.why) return '';
  return g.why.startsWith('tool:') ? 'tool' : known.includes(g.why) ? (g.why as 'table') : 'filesystem';
}

/** Space that a mounted disk does not use yet (STO-06). */
export function More({ b, changed }: { b: Block; changed: () => void }) {
  const t = useT('sto');
  const [open, setOpen] = useState(false);
  const g = b.grow;
  if (!g) return null;
  const stop = way(g);
  return (
    <>
      <Notice tone={stop ? 'warning' : 'info'} title={stop === 'swap' ? t('grow.swapBehind') : t('grow.more', { size: format.bytes(g.more) })} action={!stop && can('storage.manage') ? { label: t('grow.do'), icon: ArrowUpFromLine, run: () => setOpen(true) } : undefined}>
        {stop ? t(`grow.way.${stop}`, { name: g.way ?? g.why?.slice(5) ?? '' }) : t('grow.moreBody')}
      </Notice>
      {open && <Enlarge b={b} g={g} onClose={() => setOpen(false)} changed={changed} />}
    </>
  );
}

function Enlarge({ b, g, onClose, changed }: { b: Block; g: Grow; onClose: () => void; changed: () => void }) {
  const t = useT('sto');
  const place = b.mounts[0]!;
  const [part, setPart] = useState<'all' | 'part'>('all');
  const most = Math.floor(g.more / 1e9);
  const [gb, setGb] = useState<number | null>(Math.max(1, Math.floor(most / 2)));
  const [done, setDone] = useState<Grown | null>(null);
  // A file system that only fills what it has already takes all of it.
  const partly = most >= 2 && g.steps.some((s) => s !== 'filesystem');
  const run = useRun<object, Grown>('disks.grow', setDone, () => ({ title: t('grow.askTitle', { place: display(place) }), body: t('grow.askBody'), verb: t('grow.do'), keep: t('grow.leave') }));
  // The list is read again only now: with it this notice, and the dialog in it, go away.
  const close = () => { onClose(); if (done) changed(); };
  const wrong = part === 'part' && (gb === null || gb < 1 || gb > most);
  return (
    <Dialog open onClose={close} title={done ? t('grow.done') : t('grow.title', { place: display(place) })} description={done ? undefined : t('grow.body')}>
      {done ? (
        <div className="flex flex-col gap-3"><p>{t('grow.result', { before: format.bytes(done.before), after: format.bytes(done.after) })}</p><div className="flex justify-end"><Button variant="primary" onClick={close}>{t('add.close')}</Button></div></div>
      ) : (
        <Form submit={t('grow.do')} busy={run.busy} fault={run.fault} onCancel={close} cancel={t('grow.leave')} disabledReason={wrong ? t('grow.partWrong', { most }) : undefined}
          onSubmit={() => void run.go({ device: b.name, mark: b.mark, place, ...(part === 'part' && gb && { more: gb * 1e9 }) })}>
          <Notice tone="warning" title={t('grow.snapshot')}>{t('grow.snapshotBody')}</Notice>
          <p>{t('grow.steps', { steps: format.list(g.steps.map((s) => t(`grow.step.${s as 'partition'}`))) })}</p>
          {partly && <Choice label={t('grow.use')} value={part} onChange={setPart} options={[{ value: 'all', label: t('grow.all', { size: format.bytes(g.more) }) }, { value: 'part', label: t('grow.part'), hint: t('grow.partHint') }]} />}
          {partly && part === 'part' && <Field label={t('grow.howMuch')} check={() => (wrong ? t('grow.partWrong', { most }) : null)}><NumberInput value={gb} onChange={setGb} min={1} max={most} unit="GB" /></Field>}
          {run.job && <JobProgress job={run.job} />}
        </Form>
      )}
    </Dialog>
  );
}
