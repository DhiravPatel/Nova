import { useState } from 'react';
import { useT } from '@/i18n';
import { format, notify, useRun, useUnsaved, useWish } from '@/sdk';
import { Button, Checkbox, Code, CodeBlock, Combobox, Disclosure, Field, Form, JobProgress, List, Notice, Segmented, Select, TextArea, TextInput, View } from '@/ui';
import type { Known, Service, SetOut, Settings as Data } from './types.ts';

/** Changes beside the original (SVC-06): a form for what people change most, or the text of the addition. */
export function Settings({ service: s }: { service: Service }) {
  const one = useWish<Data>('services.settings', { unit: s.unit }, { keep: true });
  // The state that was opened stays: a change by others is refused when saving.
  return <View state={one} skeleton="text">{(d) => <Editor key={d.print} data={d} service={s} again={() => one.retry()} />}</View>;
}

function Editor({ data: d, service: s, again }: { data: Data; service: Service; again: () => void }) {
  const t = useT('svc');
  const [view, setView] = useState<'form' | 'text'>(d.form.length ? 'form' : 'text');
  const [values, setValues] = useState<Record<string, string>>({});
  const [text, setText] = useState(d.text);
  const [later, setLater] = useState(false);
  const save = useRun<Record<string, unknown>, SetOut>('services.settings.set', (o) => {
    notify({ tone: 'success', text: t(o.version === '' ? 'set.same' : o.restarted ? 'set.doneNow' : 'set.doneLater', { name: s.name }) });
    setValues({});
    again();
  }, () => ({ title: t('set.ask', { name: s.name }), body: t(later || !d.runs ? 'set.askLater' : d.vital ? 'set.askVital' : 'set.askNow'), verb: t('set.verb'), keep: t('ask.keep') }));
  const dirty = Object.keys(values).length > 0 || text !== d.text;
  useUnsaved(dirty && !save.busy ? { name: s.name } : null);
  const field = String(save.fault?.data?.['field'] ?? '');
  const line = save.fault?.data?.['line'];
  const put = (k: string, was: string, v: string) => setValues((l) => { const n = { ...l, [k]: v }; if (v === was) delete n[k]; return n; });
  return (
    <div className="flex max-w-prose flex-col gap-4">
      <p>{t('set.body')}</p>
      <Segmented label={t('set.view')} value={view} onChange={(v) => { setView(v); save.clear(); }} options={[...(d.form.length ? [{ value: 'form' as const, label: t('set.form') }] : []), { value: 'text' as const, label: t('set.text') }]} />
      {view === 'form' && text !== d.text && <Notice tone="info">{t('set.other')}</Notice>}
      {save.job && <JobProgress job={save.job} />}
      <Form submit={t(later || !d.runs ? 'set.save' : 'set.saveNow')} busy={save.busy} fault={field === 'text' || d.form.some((f) => f.key === field) ? null : save.fault} disabledReason={dirty ? undefined : t('set.nothing')}
        onSubmit={() => save.go({ unit: s.unit, seen: d.print, later: later || !d.runs, ...(view === 'form' ? { values } : { text }) })}>
        {view === 'form' ? d.form.map((f) => (
          <Field key={f.key} label={t.has(`set.key.${f.key}`) ? t(`set.key.${f.key}`) : f.key} error={field === f.key ? save.fault?.message : undefined}
            hint={<>{t.has(`means.${f.key}`) && <>{t(`means.${f.key}`)} </>}{f.from ? t(f.ours ? 'set.ours' : 'set.from', { file: f.from }) : t('set.usual')}</>}>
            <Value of={f.key} known={d.known.find((k) => k.key === f.key)} value={values[f.key] ?? f.value} onChange={(v) => put(f.key, f.value, v)} />
          </Field>
        )) : (
          <>
            <Field label={t('set.addition')} hint={t('set.additionHint')} error={field === 'text' ? `${save.fault?.message ?? ''} ${save.fault?.next ?? ''}${line && !save.fault?.message.includes(String(line)) ? ` ${t('set.line', { line: String(line) })}` : ''}` : undefined}>
              <TextArea mono rows={12} value={text} onChange={setText} />
            </Field>
            <Insert known={d.known} root={d.root} add={(k) => setText((x) => insert(x, k))} />
          </>
        )}
        {d.runs && <Checkbox checked={later} onChange={setLater} label={t('set.later')} hint={t('set.laterHint')} />}
      </Form>
      {d.versions.length > 0 && (
        <Disclosure title={t('set.versions', { count: d.versions.length })}>
          <List label={t('set.versionsLabel')} items={d.versions} itemKey={(v) => v.id} render={(v) => (
            <div className="flex flex-col gap-2">
              <span className="flex flex-wrap items-center justify-between gap-2"><span>{format.dateTime(v.at)}{v.person && ` · ${v.person}`}</span><Button small onClick={() => { setView('text'); setText(v.text); }}>{t('set.take')}</Button></span>
              {v.text ? <CodeBlock label={format.dateTime(v.at)} text={v.text} wrap maxHeight="8rem" /> : <span className="text-soft">{t('set.original')}</span>}
            </div>
          )} />
        </Disclosure>
      )}
    </div>
  );
}

function Value({ of, known, value, onChange }: { of: string; known?: Known; value: string; onChange: (v: string) => void }) {
  const t = useT('svc');
  const list = known?.values ?? (known?.kind === 'bool' ? ['yes', 'no'] : undefined);
  if (!list) return <TextInput mono value={value} onChange={onChange} />;
  const options = [{ value: '', label: t('set.default') }, ...list.map((v) => ({ value: v, label: t.has(`set.value.${of}.${v}`) ? t(`set.value.${of}.${v}`) : t.has(`set.value.${v}`) ? t(`set.value.${v}`) : v }))];
  return <Select value={value} onChange={onChange} options={options.some((o) => o.value === value) ? options : [...options, { value, label: value }]} />;
}

/** Puts a setting into its section. A list starts empty in an addition, or it would only grow. */
function insert(text: string, k: Known): string {
  const rows = text.replace(/\n+$/, '').split('\n').filter((r, _, l) => r || l.length > 1);
  const add = [`${k.key}=`];
  const at = rows.findIndex((r) => r.trim() === `[${k.section}]`);
  if (at < 0) return [...rows, ...(rows.length ? [''] : []), `[${k.section}]`, ...add].join('\n');
  let end = rows.findIndex((r, i) => i > at && r.trim().startsWith('['));
  if (end < 0) end = rows.length;
  while (end > at + 1 && !rows[end - 1]!.trim()) end--;
  return [...rows.slice(0, end), ...add, ...rows.slice(end)].join('\n');
}

function Insert({ known, root, add }: { known: Known[]; root: boolean; add: (k: Known) => void }) {
  const t = useT('svc');
  const [name, setName] = useState('');
  const k = known.find((x) => x.key === name);
  return (
    <div className="flex flex-col gap-2">
      <Field label={t('set.find')} hint={k ? <>{t.has(`means.${k.key}`) && `${t(`means.${k.key}`)} `}{k.values ? t('set.choices', { values: k.values.join(', ') }) : k.max ? t('set.range', { min: format.number(k.min ?? 0), max: format.number(k.max) }) : ''}{k.list && ` ${t('set.list')}`}</> : t(root ? 'set.findRoot' : 'set.findHint')}>
        <Combobox mono value={name} onChange={setName} options={known.map((x) => ({ value: x.key, label: x.key, hint: t.has(`means.${x.key}`) ? t(`means.${x.key}`) : undefined }))} />
      </Field>
      {k && <div><Button small onClick={() => { add(k); setName(''); }}>{t('set.insert')} <Code>{k.key}</Code></Button></div>}
    </div>
  );
}
