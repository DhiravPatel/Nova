import { ExternalLink } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useT } from '@/i18n';
import { canOpenObject, openApp, openObject, useAction, useWindow } from '@/sdk';
import { Button, CodeBlock, Disclosure, Field, Form, Notice, TextArea, Time } from '@/ui';
import { appOf } from './parts.tsx';
import type { ErrorOut, Explained } from './types.ts';

export function Errors({ first, from }: { first: string; from: string }) {
  const t = useT('hlp');
  const [text, setText] = useState(first);
  const [out, setOut] = useState<ErrorOut | null>(null);
  const ask = useAction<{ text: string; app?: string }, ErrorOut>('hlp.error', { faults: 'inline', onDone: setOut });
  const { run } = ask;
  useEffect(() => { if (first) void run({ text: first, app: from || undefined }); }, [first, from, run]);
  return (
    <div className="h-full overflow-y-auto p-(--pad)">
      <div className="max-w-prose">
        <Form submit={t('error.look')} busy={ask.busy} fault={ask.fault} onSubmit={() => ask.run({ text, app: from || undefined })}>
          <Field label={t('error.text')} hint={t('error.hint')} required><TextArea value={text} onChange={setText} rows={3} mono /></Field>
        </Form>
        <div aria-live="polite">{out && <Answer out={out} />}</div>
      </div>
    </div>
  );
}

function Answer({ out }: { out: ErrorOut }) {
  const t = useT('hlp');
  const { setParams } = useWindow();
  const [main, ...others] = out.found;
  return (
    <div className="mt-5 flex flex-col gap-5">
      {out.says && (
        <div>
          <h2 className="text-title font-semibold">{out.says}</h2>
          <p className="text-soft">{out.next}</p>
          {out.parts.length > 0 && <dl className="mt-3 grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-3 gap-y-1">{out.parts.map((p) => <div key={p.text} className="contents"><dt className="max-w-60 font-mono text-small [overflow-wrap:anywhere]">{p.text}</dt><dd>{p.why}</dd></div>)}</dl>}
          <Button className="mt-3" onClick={() => setParams({ tab: 'report' })}>{t('error.report')}</Button>
        </div>
      )}
      {main && <One e={main} />}
      {out.before.length > 0 && (
        <section>
          <h2 className="mb-1 font-semibold">{t('error.before')}</h2>
          <ul className="flex flex-col gap-2">
            {out.before.map((b, i) => (
              <li key={i} className="rounded-md border border-line p-3">
                <p><Time at={b.at} /> · {b.title}{b.object.name ? ` · ${b.object.name}` : ''}</p>
                {b.worked && <p className="text-soft">{t('error.worked')} <Time at={b.worked} /></p>}
                {b.helped.length > 0 && <><p className="mt-1">{t('error.helped')}</p><ul className="list-disc pl-5">{b.helped.map((h) => <li key={h}>{h}</li>)}</ul></>}
                {canOpenObject(b.object) && <Button small className="mt-2" onClick={() => openObject(b.object)}>{t('error.openObject', { name: b.object.name })}</Button>}
              </li>
            ))}
          </ul>
        </section>
      )}
      {others.length > 0 && <Disclosure title={t('error.others', { count: others.length })}><div className="flex flex-col gap-5">{others.map((e, i) => <One key={i} e={e} />)}</div></Disclosure>}
      {!out.says && <Disclosure title={t('error.cleaned')}><CodeBlock text={out.text} label={t('error.cleaned')} wrap /></Disclosure>}
    </div>
  );
}

function One({ e }: { e: Explained }) {
  const t = useT('hlp');
  const { setParams } = useWindow();
  const app = appOf(e.app, e.module);
  return (
    <section>
      <h2 className="text-title font-semibold [overflow-wrap:anywhere]">{e.message}</h2>
      <p className="text-small text-soft">{[e.code, e.program, e.feature].filter(Boolean).join(' · ')}</p>
      {e.causes.length > 0 && <><h3 className="mt-3 font-semibold">{t('error.cause')}</h3>{e.causes.length === 1 ? <p>{e.causes[0]}</p> : <ol className="list-decimal pl-5">{e.causes.map((c) => <li key={c}>{c}</li>)}</ol>}</>}
      {e.effect && <><h3 className="mt-3 font-semibold">{t('error.effect')}</h3><p>{e.effect}</p></>}
      {e.next && <><h3 className="mt-3 font-semibold">{t('error.solution')}</h3><p>{e.next}</p></>}
      <div className="mt-3 flex flex-wrap gap-2">
        {app && app.id !== 'help' && <Button variant="primary" icon={app.icon} onClick={() => openApp(app.id)}>{t('error.open')}</Button>}
        {e.code && <Button onClick={() => setParams({ tab: 'report', code: e.code })}>{t('error.report')}</Button>}
        {e.more && <Button icon={ExternalLink} onClick={() => window.open(e.more, '_blank', 'noopener,noreferrer')}>{t('error.more', { program: e.program ?? '' })}</Button>}
      </div>
      {e.more && <div className="mt-1 text-small text-soft"><Notice tone="neutral">{t('error.outside')}</Notice></div>}
    </section>
  );
}
