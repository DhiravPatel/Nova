import { ArrowLeft } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useDraft, useRecent, useWindow, useWish } from '@/sdk';
import { Badge, Button, CodeBlock, Disclosure, KeyValue, Notice, Page, PlainTable, Section, Select, View } from '@/ui';
import { Mark, until } from './App.tsx';
import { example, languages, names, type Language } from './examples.ts';
import { rows } from './schema.ts';
import { Try } from './Try.tsx';
import type { Detail, Func } from './types.ts';

/** One function: what it does, what it needs, what it takes and gives, and a place to try it. */
export function FunctionPage({ f, onBack }: { f: Func; onBack: () => void }) {
  const t = useT('interface');
  const detail = useWish<Detail>('api.functions.get', { name: f.name });
  return (
    <Page padded>
      <div className="mb-4">
        <div className="mb-2"><Button small variant="quiet" icon={ArrowLeft} onClick={onBack}>{t('back')}</Button></div>
        <h2 className="flex flex-wrap items-center gap-2 text-title font-semibold"><span className="min-w-0 font-mono [overflow-wrap:anywhere]">{f.name}</span><Mark f={f} /></h2>
        <p className="text-soft">{f.title}</p>
      </div>
      <div className="mb-6 flex flex-col gap-3">
        {f.state === 'trial' && <Notice tone="warning" title={t('trial.title')}>{t('trial.body')}</Notice>}
        {f.ends && <Notice tone="warning" title={t('ending.title')}>{until(t, f.ends)}</Notice>}
        {!f.may && <Notice tone="warning" title={t('missing.title')}>{t('missing.body', { right: f.allows || f.permission })}</Notice>}
        <KeyValue items={[
          { label: t('fact.right'), value: f.permission ? <>{f.allows} <span className="font-mono text-small text-soft">{f.permission}</span></> : t('fact.anybody') },
          { label: t('fact.risk'), value: t(`risk.${f.risk}`) },
          { label: t('fact.confirm'), value: t(f.confirm ? 'fact.confirmYes' : 'fact.confirmNo') },
          { label: t('fact.command'), value: <span className="font-mono">{`nova ${f.words}`}</span>, copy: `nova ${f.words}` },
        ]} />
      </div>
      <View state={detail} skeleton="text">{(d) => <Inside d={d} />}</View>
    </Page>
  );
}

function Inside({ d }: { d: Detail }) {
  const t = useT('interface');
  const { params } = useWindow();
  const recent = useRecent().find((r) => r.id === params.recent && r.action === d.name);
  const [input, setInput] = useState<Record<string, unknown>>(recent?.input ?? {});
  const language = useDraft<Language>('interface-language', 'curl');
  const l = languages.includes(language.value) ? language.value : 'curl';
  const fields = rows(d.input, d.schemas);
  const answer = rows(d.output, d.schemas);
  const table = (what: string, list: typeof fields) => <PlainTable label={t(what)} head={[t('field.name'), t('field.type')]} rows={list.map((r) => ({ key: r.path, cells: [<span key="n" className="font-mono text-small">{r.path}</span>, <span key="t" className="text-small">{r.type}</span>] }))} />;
  return (
    <>
      <Section title={t('try.title')} description={t('try.about')}>
        {recent?.less && <div className="mb-3"><Notice>{t('recent.less')}</Notice></div>}
        <Try d={d} input={input} onInput={setInput} />
      </Section>
      <Section title={t('example.title')} description={t('example.about')} actions={<Select small label={t('example.language')} value={l} onChange={language.set} options={languages.map((x) => ({ value: x, label: names[x] }))} />}>
        <CodeBlock label={t('example.title')} text={example(l, d, input, location.origin, t('example.object'))} />
      </Section>
      <Section title={t('fields.title')}>{fields.length ? table('fields.title', fields) : <p className="text-soft">{t('fields.none')}</p>}</Section>
      {d.kind === 'wish' && <Section title={t('answer.title')} description={t('answer.about')}>{answer.length ? <Disclosure title={t('answer.show', { count: answer.length })}>{table('answer.title', answer)}</Disclosure> : <p className="text-soft">{t('answer.none')}</p>}</Section>}
      <Section title={t('errors.title')} description={t('errors.about')}>
        {d.errors.length === 0 ? <p className="text-soft">{t('errors.none')}</p> : (
          <ul className="flex flex-col gap-3">{d.errors.map((e) => <li key={e.code}><Badge>{e.code}</Badge> <span>{e.says}</span><p className="text-small text-soft">{e.when} {e.next}</p></li>)}</ul>
        )}
      </Section>
    </>
  );
}
