import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useWish, type Job } from '@/sdk';
import { Badge, Checkbox, Choice, Dialog, Disclosure, Field, Form, List, Notice, NumberInput, PasswordInput, Select, TextInput, View } from '@/ui';
import { ending, baseOf, display, parentOf } from './names.ts';
import type { ArchiveLook, Measured } from './types.ts';
import { name, watch } from './work.tsx';

const formats = [{ value: 'zip', ending: '.zip' }, { value: 'tar.gz', ending: '.tar.gz' }, { value: 'tar.zst', ending: '.tar.zst' }] as const;
type Format = (typeof formats)[number]['value'];

/** One archive out of the chosen items (FIL-12). */
export function CompressDialog({ paths, onClose }: { paths: string[]; onClose: () => void }) {
  const t = useT('fil');
  const to = parentOf(paths[0]!);
  const [kind, setKind] = useState<Format>('zip');
  const stem = display(paths.length === 1 ? baseOf(paths[0]!) : baseOf(to) === '/' ? t('pack.usual') : baseOf(to));
  const [text, setText] = useState(stem);
  const [lean, setLean] = useState(false);
  const m = useWish<Measured>('files.measure', { paths });
  const heavy = m.data?.heavy ?? [];
  const go = useAction<Record<string, unknown>, Job>('files.compress', { faults: 'inline', onDone: (j) => { watch(j); onClose(); } });
  const end = formats.find((f) => f.value === kind)!.ending;
  const full = text.trim().toLowerCase().endsWith(end) ? text.trim() : text.trim() + end;
  return (
    <Dialog open onClose={onClose} title={paths.length === 1 ? t('pack.title', { name: name(paths[0]!) }) : t('pack.titleMany', { count: paths.length })}>
      <Form submit={t('pack.submit')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ paths, to, name: full, format: kind, ...(lean ? { leaveOut: [...new Set(heavy.map((h) => baseOf(h.path)))] } : {}) })}>
        <Choice label={t('download.format')} value={kind} onChange={setKind} options={formats.map((f) => ({ value: f.value, label: t(`pack.formats.${f.value.replace('.', '-')}`), hint: t(`pack.hints.${f.value.replace('.', '-')}`) }))} />
        <Field label={t('name')} required check={() => (/\//.test(text) ? t('rename.slash') : null)} hint={t('pack.becomes', { name: full, folder: display(to) })}><TextInput mono autoFocus value={text} onChange={(v) => { setText(v); go.clear(); }} /></Field>
        {heavy.length > 0 && <Checkbox label={t('download.lean', { size: format.bytes(heavy.reduce((n, h) => n + h.size, 0)) })} checked={lean} onChange={setLean} />}
        {m.data && <p className="text-soft">{t(m.data.partial ? 'download.atLeast' : 'download.facts', { files: m.data.files, size: format.bytes(m.data.bytes) })}</p>}
        {!!m.data?.secrets.length && <Notice tone="warning" title={t('download.secrets', { count: m.data.secrets.length })}>{format.list(m.data.secrets.slice(0, 5).map(display))}</Notice>}
      </Form>
    </Dialog>
  );
}

const encodings = ['utf-8', 'cp437', 'cp850', 'windows-1252', 'shift-jis', 'gbk', 'big5', 'euc-kr', 'windows-1251', 'cp866'];
const GB = 1e9;

/** Looks into an archive and unpacks it, or single entries of it. Nothing is written before the person has seen what is inside. */
export function ExtractDialog({ path, only: first, onClose }: { path: string; only?: string[]; onClose: () => void }) {
  const t = useT('fil');
  const [encoding, setEncoding] = useState('');
  const look = useWish<ArchiveLook>('files.archive.look', { path, ...(encoding ? { encoding } : {}) }, { keep: true });
  const [here, setHere] = useState(false);
  const [only, setOnly] = useState<ReadonlySet<string>>(new Set(first));
  const [password, setPassword] = useState('');
  const [sure, setSure] = useState(false);
  const [limit, setLimit] = useState<number | null>(null);
  const go = useAction<Record<string, unknown>, Job>('files.extract', { faults: 'inline', onDone: (j) => { watch(j); onClose(); } });
  const to = parentOf(path);
  return (
    <Dialog open onClose={onClose} size="large" title={t('unpack.title', { name: name(path) })}>
      <View state={look} skeleton="text">
        {(a) => {
          const space = a.free;
          const most = limit ?? Math.max(1, Math.floor(Math.min(space / 2, 10 * GB) / GB));
          const small = !a.suspicious && !only.size && a.bytes > space;
          return (
            <Form submit={t(only.size ? 'unpack.submitSome' : 'unpack.submit', { count: only.size })} busy={go.busy} fault={go.fault} onCancel={onClose}
              disabledReason={small ? t('unpack.tooSmall', { need: format.bytes(a.bytes), free: format.bytes(space) }) : a.suspicious && !sure ? t('unpack.confirmFirst') : a.password && !password ? t('unpack.password') : undefined}
              onSubmit={() => !small && (!a.suspicious || sure) && (!a.password || password) && go.run({
                path, to, ...(here ? { here } : {}), ...(only.size ? { only: [...only] } : {}), ...(encoding ? { encoding } : {}), ...(password ? { password } : {}), ...(a.suspicious ? { limit: most * GB } : {}),
              })}>
              <p>{t(a.partial ? 'unpack.atLeast' : 'unpack.facts', { files: a.files, folders: a.folders, size: format.bytes(a.bytes), free: format.bytes(space) })}</p>
              {a.suspicious && (
                <Notice tone="danger" title={t('unpack.suspicious', { size: format.bytes(a.bytes) })}>
                  <div className="mt-2 flex flex-wrap items-end gap-4">
                    <Checkbox label={t('unpack.sure')} checked={sure} onChange={setSure} />
                    <Field label={t('unpack.limit')} required><NumberInput min={1} max={Math.max(1, Math.floor(space / GB))} unit="GB" value={most} onChange={setLimit} /></Field>
                  </div>
                </Notice>
              )}
              {a.unsafeCount > 0 && <Notice tone="warning" title={t('unpack.outside')}>{format.list(a.unsafe.slice(0, 5).map(display))}</Notice>}
              {a.damaged && <Notice tone="warning" title={t('unpack.damaged')} />}
              {small && <Notice tone="danger" title={t('unpack.tooSmall', { need: format.bytes(a.bytes), free: format.bytes(space) })} />}
              {a.password && <Field label={t('unpack.password')} hint={t('unpack.passwordHint')} required error={go.fault?.code === 'FIL-12-E2' ? go.fault.message : null}><PasswordInput autoComplete="off" value={password} onChange={(v) => { setPassword(v); go.clear(); }} /></Field>}
              <Choice label={t('unpack.where')} value={here ? 'here' : 'new'} onChange={(v) => setHere(v === 'here')} options={[{ value: 'new', label: t('unpack.new', { name: display(a.folder) }), hint: t('unpack.newHint') }, { value: 'here', label: t('unpack.here', { folder: display(baseOf(to)) }), hint: t('unpack.hereHint') }]} />
              {(a.unsure || encoding) && (
                <Field label={t('unpack.encoding')} required hint={t('unpack.encodingHint')}><Select value={encoding || a.encoding} onChange={(e) => { setEncoding(e); setOnly(new Set()); }} options={[...new Set([a.encoding, ...encodings])].map((e) => ({ value: e, label: e.toUpperCase() }))} /></Field>
              )}
              <Disclosure title={t('unpack.only')} open={!!first || !!a.unsure}>
                <div className="max-h-64 overflow-auto rounded-md border border-line px-2">
                  <List label={t('preview.archiveList')} items={a.items} itemKey={(i) => i.name} render={(i) => (
                    <span className="flex items-center gap-3">
                      <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{i.unsafe ? <>{display(i.name)} <Badge tone="warning">{t('preview.unsafe')}</Badge></> : <Checkbox label={display(i.name)} checked={only.has(i.name)} onChange={(on) => setOnly((o) => { const n = new Set(o); if (on) n.add(i.name); else n.delete(i.name); return n; })} />}</span>
                      {!i.folder && <span className="text-small text-soft tabular-nums">{format.bytes(i.size)}</span>}
                    </span>
                  )} />
                </div>
                {a.more && <p className="text-small text-soft">{t('unpack.more', { count: a.items.length })}</p>}
              </Disclosure>
            </Form>
          );
        }}
      </View>
    </Dialog>
  );
}
/** Archives that NOVA can open. A single compressed file counts as well. */
export const isArchive = (n: string) => /^\.(zip|tar|tgz|tbz2|txz|tzst|gz|xz|bz2|zst|tar\.(gz|xz|bz2|zst))$/.test(ending(n));
