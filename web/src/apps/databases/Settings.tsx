import { useState } from 'react';
import { useT } from '@/i18n';
import { can, format, useAction } from '@/sdk';
import { display } from '@/shared/names';
import { Button, Checkbox, Choice, Dialog, Form, Field, KeyValue, Notice, NumberInput, Page, Section, Switch } from '@/ui';
import { LabelField } from './Overview.tsx';
import type { Connection, Level } from './types.ts';
import { kindName, useParams } from './work.tsx';

/** How careful NOVA is with this database, and how one gets rid of it. */
export function Settings({ c }: { c: Connection }) {
  const t = useT('dbs');
  const { go } = useParams();
  const may = can('databases.settings');
  const [level, setLevel] = useState<Level>(c.level);
  const [label, setLabel] = useState(c.label);
  const [ask, setAsk] = useState<number | null>(c.ask);
  const [refuseDrop, setDrop] = useState(c.refuseDrop);
  const [refuseAll, setAll] = useState(c.refuseAll);
  const [remove, setRemove] = useState(false);
  const save = useAction<Record<string, unknown>>('databases.safety', {
    faults: 'inline', invalidate: 'databases.overview', done: () => t('safety.done'),
    ask: () => ({ title: t('safety.ask', { name: c.name }), body: t(`level.${level}Hint`), verb: t('safety.save'), keep: t('safety.keep') }),
  });
  const forget = useAction<{ connection: string }>('databases.forget', { invalidate: 'databases.overview', done: () => t('forget.done'), undo: (_, i) => ({ action: 'databases.forget.back', input: i }), onDone: () => go({}) });
  return (
    <Page padded>
      <div className="max-w-2xl">
        <Section title={t('safety.title')} description={t('safety.body')}>
          {!may && <div className="mb-3"><Notice>{t('safety.mayNot')}</Notice></div>}
          {may ? (
            <Form submit={t('safety.save')} busy={save.busy} fault={save.fault} onSubmit={() => save.run({ connection: c.id, name: c.name, level, label, ask: ask ?? 0, refuseDrop, refuseAll })}>
              <LabelField value={label} onChange={setLabel} />
              <Field label={t('safety.level')} required><Choice label={t('safety.level')} value={level} onChange={setLevel} options={(['read', 'check', 'free'] as const).map((value) => ({ value, label: t(`level.${value}`), hint: t(`level.${value}Hint`) }))} /></Field>
              {level === 'free' && label === 'production' && <Notice tone="warning">{t('safety.freeProduction')}</Notice>}
              {level === 'check' && <Field label={t('safety.askFrom')} hint={t('safety.askHint')} required><NumberInput value={ask} onChange={setAsk} min={0} max={1_000_000} unit={t('safety.rows')} /></Field>}
              <Switch label={t('safety.drop')} hint={t('safety.dropHint')} checked={refuseDrop} onChange={setDrop} />
              <Switch label={t('safety.all')} hint={t('safety.allHint')} checked={refuseAll} onChange={setAll} />
            </Form>
          ) : <KeyValue items={[{ label: t('safety.level'), value: t(`level.${c.level}`) }, { label: t('connect.label'), value: t(`label.${c.label}`) }, { label: t('safety.askFrom'), value: format.number(c.ask) }]} />}
        </Section>
        <Section title={t('safety.connection')} actions={can('databases.connect') && <Button small onClick={() => go({ connect: true, edit: c.id })}>{t('connect.edit')}</Button>}>
          <KeyValue items={[
            { label: t('connect.kind'), value: `${kindName(t, c.kind)} ${c.version}` },
            { label: t('connect.host'), value: `${c.host}:${c.port}`, copy: `${c.host}:${c.port}` },
            { label: t('connect.database'), value: display(c.database) },
            { label: t('connect.user'), value: display(c.user) },
            { label: t('safety.rights'), value: t(`account.${c.account}`) },
            { label: t('connect.tls'), value: t(`tls.${t.has(`tls.${c.tls}`) ? c.tls : 'off'}`) },
            ...(c.tunnel ? [{ label: t('tunnel.host'), value: `${c.tunnel.user}@${c.tunnel.host}:${c.tunnel.port}` }] : []),
            ...(c.projectName ? [{ label: t('connect.project'), value: display(c.projectName) }] : []),
            { label: t('safety.by'), value: c.by || '–' },
          ]} />
        </Section>
        {can('databases.connect') && <Section title={t('forget.title')} description={t('forget.body')}><Button busy={forget.busy} onClick={() => forget.run({ connection: c.id })}>{t('forget.verb')}</Button></Section>}
        {c.installed && can('databases.create') && <Section title={t('remove.title')} description={t('remove.body')}><Button variant="danger" onClick={() => setRemove(true)}>{t('remove.verb')}</Button></Section>}
      </div>
      {remove && <RemoveDialog what={{ connection: c.id }} name={c.name} bytes={c.bytes} onClose={() => setRemove(false)} onDone={() => go({})} />}
    </Page>
  );
}

/** The program and its content are two questions. */
export function RemoveDialog({ what, name, bytes, onClose, onDone }: { what: { connection: string } | { installed: string }; name: string; bytes: number; onClose: () => void; onDone: () => void }) {
  const t = useT('dbs');
  const [data, setData] = useState(false);
  const [sure, setSure] = useState(false);
  const remove = useAction<{ connection?: string; installed?: string; name: string; data: boolean }>('databases.remove', {
    faults: 'inline', invalidate: 'databases.overview', done: (_, i) => t(i.data ? 'remove.doneData' : 'remove.done', { name }), onDone,
    ask: (i) => ({ title: t('remove.ask', { name }), body: t(i.data ? 'remove.askData' : 'remove.askBody'), verb: t('remove.verb'), keep: t('remove.keep'), danger: true }),
  });
  return (
    <Dialog open sticky onClose={onClose} title={t('remove.ask', { name: display(name) })}>
      <Form danger submit={t('remove.verb')} busy={remove.busy} fault={remove.fault} onCancel={onClose} onSubmit={() => remove.run({ ...what, name, data })}>
        <Field label={t('remove.content')} required><Choice label={t('remove.content')} value={data ? 'all' : 'stay'} onChange={(v) => { setData(v === 'all'); setSure(false); }} options={(['stay', 'all'] as const).map((value) => ({ value, label: t(`remove.${value}`), hint: t(`remove.${value}Hint`) }))} /></Field>
        {data && <Field label={t('remove.sure')} required check={() => (sure ? null : t('admit.sureNeeded'))}><Checkbox label={t('remove.sureText', { size: bytes >= 0 ? format.bytes(bytes) : display(name) })} checked={sure} onChange={setSure} /></Field>}
      </Form>
    </Dialog>
  );
}
