import { useState } from 'react';
import { useT } from '@/i18n';
import { format, openApp, useAction, useCan, useWish } from '@/sdk';
import { Button, Dialog, Disclosure, Field, Form, List, Notice, Page, SearchInput, Section, Select, Switch, TextInput, Time, View } from '@/ui';
import { network, short } from './nets.ts';
import type { Block, Blocks as B } from './types.ts';

const list = 'security.blocks.list';

/** Who has tried too often, and is kept out for a time (SEC-06). */
export function Blocks() {
  const t = useT('sec');
  const may = useCan('security.block');
  const settings = useCan('server.settings');
  const [search, setSearch] = useState('');
  const [add, setAdd] = useState(false);
  const [never, setNever] = useState(false);
  const state = useWish<B>(list, { search }, { on: 'attacker.blocked', keep: true, everyMs: 30_000 });
  const release = useAction<{ net: string }>('security.blocks.release', { done: (_, x) => t('block.released', { net: short(x.net) }), invalidate: list });
  const allow = useAction<{ net: string; note: string; on: boolean }>('security.blocks.never', { done: (_, x) => t(x.on ? 'block.excepted' : 'block.unexcepted', { net: short(x.net) }), invalidate: list });
  const watch = useAction<B['watching']>('security.blocks.watch', { invalidate: list });
  return (
    <Page>
      <View state={state} tooMuch={state.data && state.data.total > state.data.blocks.length ? { shown: state.data.blocks.length, total: state.data.total, hint: t('block.narrow') } : null}>
        {(b) => (
          <div className="flex max-w-4xl flex-col gap-6 p-(--pad)">
            <div className="flex flex-col gap-3">
              <p className="text-read">{t('block.what')}</p>
              <p>{b.failures ? t('block.recent', { failures: b.failures, networks: b.networks }) : t('block.quiet')}</p>
              {!b.usable && <Notice tone="warning" title={t('wall.noNft')}>{t('wall.noNftNext')}</Notice>}
              {b.trouble && <Notice tone="warning" title={t('block.noRecords')}>{b.trouble}</Notice>}
              {b.slow && <Notice tone="warning" title={t('block.slow')}>{t('block.slowWhat')} <Time at={b.slow} as="time" /></Notice>}
              {b.doormen.map((d) => (
                <Notice key={d.name} tone="info" title={t('block.doorman', { name: d.name })}>
                  <p>{t('block.doormanWhat')}</p>
                  {d.list.length > 0 && <Disclosure title={t('block.doormanList', { count: d.list.length })}><p className="font-mono text-small [overflow-wrap:anywhere]">{d.list.slice(0, 500).join(', ')}</p></Disclosure>}
                </Notice>
              ))}
              {b.spared.length > 0 && (
                <Notice tone="warning" title={t('block.spared')}>
                  <ul>{b.spared.slice(0, 10).map((s) => <li key={s.net}>{t(`block.why.${s.why}`, { net: short(s.net), failures: s.failures, service: t(`service.${s.service}`) })} <Time at={s.at} /></li>)}</ul>
                </Notice>
              )}
            </div>
            <Section title={t('block.now', { count: b.total })} actions={may && b.usable && <Button onClick={() => setAdd(true)}>{t('block.add')}</Button>}>
              {(b.total > 20 || search) && <div className="mb-2"><SearchInput label={t('block.search')} value={search} onChange={setSearch} /></div>}
              {b.blocks.length === 0 ? <p className="text-soft">{search ? t('block.nothing', { text: search }) : t('block.none')}</p> : (
                <List<Block> label={t('block.name')} items={b.blocks} itemKey={(x) => x.net} render={(x) => (
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="min-w-0 flex-1 basis-56">
                      <span className="font-mono font-semibold [overflow-wrap:anywhere]">{short(x.net)}</span>
                      <p className="text-small text-soft">
                        {x.service === 'hand' ? t('block.byHand', { name: x.by ?? '' }) : t('block.failures', { count: x.failures, service: t(`service.${x.service}`) })}{x.reason && ` ${x.reason}`}{x.times > 1 && ` ${t('block.times', { count: x.times })}`}{' '}{t('block.until')} <Time at={x.until} as="dateTime" />
                      </p>
                    </div>
                    {may && <Button small busy={release.busy} aria-label={t('block.releaseOf', { net: short(x.net) })} onClick={() => release.run({ net: x.net })}>{t('block.release')}</Button>}
                  </div>
                )} />
              )}
            </Section>
            <Section title={t('block.never')} description={t('block.neverWhat')} actions={may && <Button onClick={() => setNever(true)}>{t('block.neverAdd')}</Button>}>
              <List label={t('block.never')} items={b.never} itemKey={(n) => `${n.net} ${n.fixed}`} render={(n) => (
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="min-w-0 flex-1 basis-56"><span className="font-mono [overflow-wrap:anywhere]">{short(n.net)}</span> <span className="text-small text-soft">{n.fixed ? t('block.fixed') : n.note}</span></div>
                  {may && !n.fixed && <Button small aria-label={t('block.neverOff', { net: short(n.net) })} onClick={() => allow.run({ net: n.net, note: '', on: false })}>{t('block.remove')}</Button>}
                </div>
              )} />
            </Section>
            <Section title={t('block.watching')} description={t('block.rule', { count: b.after, time: format.duration(b.minutes * 60_000) })}
              actions={settings && <Button onClick={() => openApp('settings', { group: 'server.SEC' })}>{t('block.settings')}</Button>}>
              {may ? (
                <div className="max-w-md">
                  <Switch label={t('service.ssh')} checked={b.watching.ssh} onChange={(ssh) => watch.run({ ...b.watching, ssh })} />
                  <Switch label={t('service.nova')} checked={b.watching.nova} onChange={(nova) => watch.run({ ...b.watching, nova })} />
                </div>
              ) : <p>{[b.watching.ssh && t('service.ssh'), b.watching.nova && t('service.nova')].filter(Boolean).join(', ') || t('block.nobody')}</p>}
            </Section>
            {add && <Add onClose={() => setAdd(false)} />}
            {never && <Never mine={b.mine} onClose={() => setNever(false)} />}
          </div>
        )}
      </View>
    </Page>
  );
}

function Add({ onClose }: { onClose: () => void }) {
  const t = useT('sec');
  const [net, setNet] = useState('');
  const [minutes, setMinutes] = useState('1440');
  const [reason, setReason] = useState('');
  const go = useAction<{ net: string; minutes: number; reason: string }, Block>('security.blocks.add', {
    faults: 'inline', invalidate: list, onDone: onClose, done: (b) => t('block.done', { net: short(b.net) }), undo: (b) => ({ action: 'security.blocks.release', input: { net: b.net } }),
  });
  return (
    <Dialog open onClose={onClose} title={t('block.add')} description={t('block.addWhat')} size="small">
      <Form submit={t('block.go')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ net: net.trim(), minutes: Number(minutes), reason })}>
        <Field label={t('block.address')} hint={t('block.addressHint')} required check={() => (network(net) && !net.includes('/') ? null : t('block.addressWrong'))}><TextInput value={net} onChange={setNet} mono /></Field>
        <Field label={t('block.time')}><Select value={minutes} onChange={setMinutes} options={['60', '1440', '10080', '43200'].map((v) => ({ value: v, label: t(`block.for.${v}`) }))} /></Field>
        <Field label={t('door.reason')}><TextInput value={reason} onChange={setReason} maxLength={200} /></Field>
      </Form>
    </Dialog>
  );
}

function Never({ mine, onClose }: { mine?: string; onClose: () => void }) {
  const t = useT('sec');
  const [net, setNet] = useState(mine ?? '');
  const [note, setNote] = useState('');
  const go = useAction<{ net: string; note: string; on: boolean }>('security.blocks.never', { faults: 'inline', invalidate: list, onDone: onClose, done: (_, x) => t('block.excepted', { net: x.net }) });
  return (
    <Dialog open onClose={onClose} title={t('block.neverAdd')} description={t('block.neverWhat')} size="small">
      <Form submit={t('block.neverGo')} busy={go.busy} fault={go.fault} onCancel={onClose} onSubmit={() => go.run({ net: net.trim(), note, on: true })}>
        <Field label={t('block.network')} hint={mine ? t('door.fromMine', { ip: mine }) : t('door.fromHint')} required check={() => (network(net) ? null : t('net.wrong', { text: net || '–' }))}><TextInput value={net} onChange={setNet} mono /></Field>
        <Field label={t('block.note')} hint={t('block.noteHint')}><TextInput value={note} onChange={setNote} maxLength={200} /></Field>
      </Form>
    </Dialog>
  );
}
