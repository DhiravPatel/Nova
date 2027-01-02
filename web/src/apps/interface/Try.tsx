import { Play, KeySquare } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { ask, can, format, isCancelled, NovaFault, openApp, toFault, useWish, wish } from '@/sdk';
import { Button, CodeBlock, Combobox, Disclosure, FaultNotice, Field, Notice, NumberInput, PasswordInput, scopeInside, Segmented, Select, TextArea, TextInput } from '@/ui';
import { how, solve } from './schema.ts';
import type { Detail, Enough, Schema, Scope, Thing } from './types.ts';

interface Answer { text: string; ms: number; more: number }
const longest = 100_000;
type Input = Record<string, unknown>;

/** Sends one request with one's own rights, or with a token as a program would. */
export function Try({ d, input, onInput }: { d: Detail; input: Input; onInput: (i: Input) => void }) {
  const t = useT('interface');
  const [by, setBy] = useState<'me' | 'token'>('me');
  const [token, setToken] = useState('');
  const [bad, setBad] = useState<Record<string, boolean>>({});
  const [busy, setBusy] = useState(false);
  const [answer, setAnswer] = useState<Answer>();
  const [fault, setFault] = useState<NovaFault | null>(null);
  const [enough, setEnough] = useState<Enough>();
  const fields = Object.entries(solve(d.input, d.schemas).properties ?? {});
  const put = (name: string, v: unknown, wrong = false) => {
    setBad((b) => ({ ...b, [name]: wrong }));
    const next = { ...input };
    if (v === undefined) delete next[name];
    else next[name] = v;
    onInput(next);
  };
  if (d.kind !== 'wish') return <Notice>{t('try.file')}</Notice>;
  const send = async () => {
    setBusy(true);
    setFault(null);
    setAnswer(undefined);
    setEnough(undefined);
    const begun = performance.now();
    try {
      const reading = d.risk === 'View';
      const out = by === 'me' ? await wish(d.name, input, { reading, ask: { title: t('try.ask', { name: d.name }), body: t('try.askBody'), verb: t('try.verb'), keep: t('try.keep') } }) : await asProgram(d.name, input, token.trim(), (object) => ask({ title: t('try.ask', { name: d.name }), body: t('try.askToken', { object }), verb: t('try.verb'), keep: t('try.keep') }));
      const all = JSON.stringify(out ?? null, null, 2);
      setAnswer({ text: all.slice(0, longest), ms: performance.now() - begun, more: Math.max(0, all.length - longest) });
    } catch (e) {
      if (!isCancelled(e)) setFault(toFault(e));
    } finally {
      setBusy(false);
    }
    // The advice is worth something after a refusal as well.
    setEnough(await wish<Enough>('api.enough', { action: d.name, input }, { reading: true, interactive: false }).catch(() => undefined));
  };
  const wrong = Object.values(bad).some(Boolean);
  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-col gap-2">
        <Segmented label={t('try.by')} value={by} onChange={setBy} options={[{ value: 'me', label: t('try.me') }, { value: 'token', label: t('try.token') }]} />
        {by === 'token' && <Field label={t('try.secret')} hint={t('try.secretHint')}><PasswordInput value={token} onChange={setToken} autoComplete="off" /></Field>}
      </div>
      {fields.length === 0 ? <p className="text-soft">{t('try.noFields')}</p> : fields.map(([name, s]) => (
        <OneField key={name} name={name} s={s} d={d} value={input[name]} onChange={(v, w) => put(name, v, w)} />
      ))}
      <div><Button variant="primary" icon={Play} busy={busy} disabledReason={wrong ? t('try.wrong') : by === 'token' && !token.trim() ? t('try.secretMissing') : undefined} onClick={() => void send()}>{t('try.send')}</Button></div>
      <div aria-live="polite" className="flex flex-col gap-4">
        {fault && <FaultNotice fault={fault} />}
        {answer && (
          <div>
            <p className="mb-1 text-small text-soft">{t('try.took', { time: format.number(Math.round(answer.ms)) })}{answer.more > 0 && ` ${t('try.more')}`}</p>
            <CodeBlock label={t('try.answer')} text={answer.text} />
          </div>
        )}
        {enough && <Advice e={enough} />}
      </div>
    </div>
  );
}

/** The narrowest token that would have been enough, at the moment in which people think about one. */
function Advice({ e }: { e: Enough }) {
  const t = useT('interface');
  const named = (s: Scope): Scope => ({ ...s, name: s.name ?? e.touches.find((x) => x.id === s.id && (!s.env || x.env === s.env))?.name ?? (s.kind === 'project' ? e.touches.find((x) => x.project === s.id && x.kind === 'project')?.name : undefined) });
  const rights = e.rights.map((r) => ({ ...r, scope: named(r.scope) }));
  return (
    <Notice tone={e.may ? 'neutral' : 'warning'} title={e.sentence} action={e.may && !e.any && can('tokens.manage') ? { label: t('enough.make'), icon: KeySquare, run: () => openApp('account', { tab: 'tokens', open: 'token', rights }) } : undefined}>
      {e.any ? t('enough.any') : (
        <>
          <p>{t(e.may ? 'enough.body' : 'enough.not')}</p>
          <ul className="list-disc pl-5">{rights.map((r, i) => <li key={i}><span className="font-mono text-small">{r.permission}</span>, {scopeInside(r.scope)}</li>)}</ul>
        </>
      )}
    </Notice>
  );
}

function OneField({ name, s, d, value, onChange }: { name: string; s: Schema; d: Detail; value: unknown; onChange: (v: unknown, wrong?: boolean) => void }) {
  const t = useT('interface');
  const kind = how(s, d.schemas);
  const pick = d.picks[name];
  const [text, setText] = useState(() => (value === undefined ? '' : kind === 'list' && Array.isArray(value) ? value.join('\n') : JSON.stringify(value, null, 2)));
  const [wrong, setWrong] = useState(false);
  if (pick && kind === 'text') return <Field label={name} hint={t('field.pick')}><Pick kind={pick} value={typeof value === 'string' ? value : ''} onChange={(v) => onChange(v || undefined)} /></Field>;
  switch (kind) {
    case 'text': return <Field label={name}><TextInput mono value={typeof value === 'string' ? value : ''} onChange={(v) => onChange(v === '' ? undefined : v)} /></Field>;
    case 'number': return <Field label={name}><NumberInput value={typeof value === 'number' ? value : null} onChange={(v) => onChange(v ?? undefined)} /></Field>;
    case 'yes': return <Field label={name}><Select value={value === true ? 'yes' : value === false ? 'no' : ''} onChange={(v) => onChange(v === '' ? undefined : v === 'yes')} options={(['', 'yes', 'no'] as const).map((v) => ({ value: v, label: t(`field.${v || 'open'}`) }))} /></Field>;
    case 'list': return <Field label={name} hint={t('field.list')}><TextArea mono rows={2} value={text} onChange={(v) => { setText(v); const l = v.split('\n').filter(Boolean); onChange(l.length ? l : undefined); }} /></Field>;
    default: return (
      <div>
        <Disclosure title={t('field.json', { name })} open={value !== undefined}>
          <Field label={name} hint={t('field.jsonHint')} error={wrong ? t('field.jsonWrong') : undefined}>
            <TextArea mono rows={4} value={text} onChange={(v) => {
              setText(v);
              if (!v.trim()) {
                setWrong(false);
                onChange(undefined);
                return;
              }
              try {
                const x: unknown = JSON.parse(v);
                setWrong(false);
                onChange(x);
              } catch {
                setWrong(true);
                onChange(value, true);
              }
            }} />
          </Field>
        </Disclosure>
      </div>
    );
  }
}

/** Real objects of this server, by their names. */
function Pick({ kind, value, onChange }: { kind: string; value: string; onChange: (v: string) => void }) {
  const list = useWish<Thing[]>('api.objects.list', { kind });
  const options = (list.data ?? []).map((o) => ({ value: o.id, label: o.name || o.id, hint: o.id }));
  return <Combobox mono value={value} onChange={onChange} options={options} />;
}

/** Sends a wish as a program does: with the token, without the sign-in of this browser. */
async function asProgram(action: string, input: Input, token: string, confirm: (object: string) => Promise<string>): Promise<unknown> {
  let object: string | undefined;
  for (;;) {
    const res = await fetch(`/api/v1/wish/${encodeURIComponent(action)}`, {
      method: 'POST', credentials: 'omit', cache: 'no-store', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify({ input, ...(object !== undefined && { confirm: { object } }) }),
    });
    const body = (await res.json()) as { data?: unknown; error?: NovaFault };
    if (!body.error) return body.data;
    const f = new NovaFault({ ...body.error, status: res.status });
    if (f.code !== 'CONFIRM' || object !== undefined) throw f;
    object = String(f.data?.['object'] ?? '');
    if ((await confirm(object)) !== 'yes') throw new NovaFault({ code: 'CANCELLED', message: '' });
  }
}
