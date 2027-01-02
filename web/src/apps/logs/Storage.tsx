import { ListOrdered, Lock, LockOpen, ScrollText } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Dialog, Notice, Page, Table, Time, Toolbar, View } from '@/ui';
import { nameOf } from './choose.ts';
import { LevelMark } from './Results.tsx';
import type { Noisy, Storage as All, Stored } from './types.ts';

/** How much every log takes, how fast it grows, and what helps (LOG-08). */
export function Storage() {
  const t = useT('log');
  const state = useWish<All>('logs.storage', {}, { on: 'log.*' });
  const [noisy, setNoisy] = useState<Stored>();
  const [rule, setRule] = useState<Stored>();
  const keep = useAction<{ key: string; kept: boolean }>('logs.source.set', { invalidate: ['logs.storage', 'logs.list'], done: (_, i) => t(i.kept ? 'storage.keptDone' : 'storage.freeDone'), undo: (_, i) => ({ action: 'logs.source.set', input: { key: i.key, kept: !i.kept } }) });
  return (
    <Page toolbar={<Toolbar label={t('tab.storage')}><Button onClick={() => openApp('settings', { group: 'LOG' })}>{t('storage.limits')}</Button></Toolbar>}>
      <View state={state} isEmpty={(d) => !d.sources.length} empty={{ title: t('none') }}>
        {(d) => (
          <div className="flex h-full min-h-0 flex-col">
            <div className="flex flex-col gap-2 p-(--pad)">
              <p>{t('storage.body', { size: format.bytes(d.limit), days: d.days })} {d.since ? <span className="text-soft">{t('storage.since')} <Time at={d.since} /></span> : <span className="text-soft">{t('storage.notYet')}</span>}</p>
              {d.missing && <Notice tone="warning" title={d.missing.message}>{d.missing.next}</Notice>}
              {d.sources.filter((s) => s.flood).map((s) => <Notice key={s.key} tone="danger" title={t('storage.flood', { name: nameOf(s, t), size: format.bytes(s.hour) })} action={{ label: t('storage.noisy'), run: () => setNoisy(s) }}>{t('storage.floodBody')}</Notice>)}
            </div>
            <div className="min-h-0 flex-1"><Table<Stored> label={t('tab.storage')} rows={d.sources} rowKey={(s) => s.key} fileName="log-storage" onOpen={setNoisy}
              menu={(rows) => (rows.length !== 1 ? [] : [
                { label: t('storage.noisy'), icon: ListOrdered, run: () => setNoisy(rows[0]) },
                { label: t('storage.rule'), icon: ScrollText, disabledReason: rows[0]!.rule ? undefined : t(rows[0]!.kept ? 'storage.isKept' : 'storage.noRule'), run: () => setRule(rows[0]) },
                { label: t(rows[0]!.kept ? 'storage.free' : 'storage.keep'), icon: rows[0]!.kept ? LockOpen : Lock, run: () => keep.run({ key: rows[0]!.key, kept: !rows[0]!.kept }) },
              ])}
              columns={[
                { id: 'name', header: t('results.source'), value: (s) => nameOf(s, t), cell: (s) => <span className="flex min-w-0 items-center gap-2"><span className="truncate" title={s.path}>{nameOf(s, t)}</span>{s.above && <Badge tone="warning">{t('storage.above')}</Badge>}{s.kept && <Badge>{t('storage.kept')}</Badge>}</span> },
                { id: 'size', header: t('storage.size'), value: (s) => (s.size < 0 ? null : s.size), cell: (s) => (s.size < 0 ? <span className="text-soft">{t('storage.unknown')}</span> : format.bytes(s.size)), width: 110, align: 'end' },
                { id: 'day', header: t('storage.day'), value: (s) => s.day, cell: (s) => format.bytes(s.day), width: 110, align: 'end' },
                { id: 'entries', header: t('storage.entries'), value: (s) => s.entries, cell: (s) => format.number(s.entries), width: 110, align: 'end', hideBelow: 620 },
                { id: 'project', header: t('files.project'), value: (s) => s.projectName ?? '', width: 130, hideBelow: 720 },
              ]} /></div>
          </div>
        )}
      </View>
      {noisy && <Loud s={noisy} onClose={() => setNoisy(undefined)} />}
      {rule && <Rule s={rule} onClose={() => setRule(undefined)} />}
    </Page>
  );
}

function Loud({ s, onClose }: { s: Stored; onClose: () => void }) {
  const t = useT('log');
  const state = useWish<Noisy>('logs.storage.noisy', { key: s.key });
  return (
    <Dialog open onClose={onClose} title={t('storage.noisyOf', { name: nameOf(s, t) })} description={t('storage.noisyBody')}>
      <View state={state} isEmpty={(d) => !d.messages.length} empty={{ title: t('storage.quiet') }}>
        {(d) => (
          <div className="flex flex-col gap-3">
            {d.short && <Notice>{t('storage.part')}</Notice>}
            <ol className="divide-y divide-line">{d.messages.map((m, i) => <li key={i} className="flex gap-3 py-2"><span className="w-14 shrink-0 text-end tabular-nums">{format.percent(m.share)}</span><span className="min-w-0 flex-1"><span className="block font-mono text-small [overflow-wrap:anywhere]">{m.title}</span><span className="flex items-center gap-2 text-small text-soft">{t('storage.times', { count: m.count })}{m.from && ` · ${m.from}`}<LevelMark level={m.level} /></span></span></li>)}</ol>
          </div>
        )}
      </View>
    </Dialog>
  );
}

/** NOVA proposes the rule; a person looks at it and saves it with raised rights. */
function Rule({ s, onClose }: { s: Stored; onClose: () => void }) {
  const t = useT('log');
  const state = useWish<{ path: string; text: string; then: 'rotate' | 'journal' }>('logs.storage.rule', { key: s.key });
  return (
    <Dialog open onClose={onClose} title={t('storage.ruleOf', { name: nameOf(s, t) })} description={t('storage.ruleBody')}>
      <View state={state} skeleton="text">
        {(r) => (
          <div className="flex flex-col gap-3">
            <p>{t('storage.file')} <span className="font-mono text-small [overflow-wrap:anywhere]">{r.path}</span></p>
            <CodeBlock label={t('storage.rule')} text={r.text} />
            <p>{t(`storage.then.${r.then}`)}</p>
            <CodeBlock label={t('storage.command')} text={r.then === 'journal' ? 'sudo systemctl restart systemd-journald' : `sudo logrotate --debug ${r.path}`} />
          </div>
        )}
      </View>
    </Dialog>
  );
}
