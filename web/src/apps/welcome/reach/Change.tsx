import { useState } from 'react';
import { Globe, Hash, Network } from 'lucide-react';
import { useT } from '@/i18n';
import { useAction, useMe, useWish } from '@/sdk';
import { Checkbox, Choice, Field, Form, Notice, NumberInput, Section, Segmented, Select, State, TextArea, TextInput, View, type Option } from '@/ui';
import { helper } from './Reach.tsx';
import { lines, type Findings, type Mode, type Plan, type Reach, type Who } from './types.ts';

const icons = { domain: Globe, number: Hash, private: Network } as const;
const single = /^[0-9a-f.:]+(\/\d{1,3})?$/i;
const fullName = /^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z0-9-]{2,}$/i;

/** Choices first, then what was found out about them, then the question. */
export function Change({ d, onClose }: { d: Reach; onClose: () => void }) {
  const t = useT('ins');
  const { server } = useMe();
  const usable = d.nets.filter((n) => !n.problem);
  const modes: Mode[] = ['domain', 'number', 'private'];
  const [mode, setMode] = useState<Mode>(usable.length && !d.v4.length && !d.v6.length ? 'private' : 'domain');
  const [name, setName] = useState('');
  const [port, setPort] = useState<number | null>(443);
  const [inner, setInner] = useState<number | null>(8443);
  const [who, setWho] = useState<Who>(d.you.length ? 'list' : 'anyone');
  const [allow, setAllow] = useState(d.you.join('\n'));
  const [proxies, setProxies] = useState('');
  const [email, setEmail] = useState('');
  const [family, setFamily] = useState<'v4' | 'v6' | 'both'>(d.v4.length ? 'v4' : 'v6');
  const [fixed, setFixed] = useState(false);
  const [card, setCard] = useState(usable[0]?.name ?? '');
  const [source, setSource] = useState<'network' | 'own' | 'self'>(usable[0]?.issues ? 'network' : 'own');
  const [inside, setInside] = useState(usable[0]?.given ?? '');
  const [keep, setKeep] = useState(false);
  const [plan, setPlan] = useState<Plan>();
  const net = usable.find((n) => n.name === card);
  const edit = <V,>(fn: (v: V) => void) => (v: V) => { setPlan(undefined); fn(v); };
  const now: Plan = {
    mode, name: mode === 'domain' ? name.trim() : mode === 'private' ? inside.trim() : '', port: (mode === 'private' ? inner : port) ?? 0, who: mode === 'private' ? 'anyone' : who,
    allow: who === 'list' && mode !== 'private' ? lines(allow) : [], proxies: mode === 'domain' ? lines(proxies) : [], keep,
    ...(mode === 'domain' && email.trim() && { email: email.trim() }), ...(mode === 'number' && { family, fixed }), ...(mode === 'private' && { card, source }),
  };
  const nets = (s: string) => () => { const wrong = lines(s).find((x) => !single.test(x)); return wrong ? t('reach.netWrong', { text: wrong }) : null; };
  const pick = (c: string) => { const n = usable.find((x) => x.name === c); setCard(c); setInside(n?.given ?? ''); setSource(n?.issues ? 'network' : 'own'); };
  const options: Option<Mode>[] = modes.map((m) => ({ value: m, label: t(`reach.modes.${m}`), hint: t(`reach.about.${m}`), icon: icons[m] }));
  const families = [...(d.v4.length ? ['v4'] : []), ...(d.v6.length ? ['v6'] : []), ...(d.v4.length && d.v6.length ? ['both'] : [])] as ('v4' | 'v6' | 'both')[];
  const nothing = mode === 'private' && !usable.length ? t('reach.noNet') : mode === 'number' && !families.length ? t('reach.noNumber') : undefined;
  return (
    <Section title={t('reach.choose')} description={t('reach.chooseBody')}>
      <Form submit={t('reach.check')} onSubmit={() => setPlan(now)} onCancel={onClose} disabledReason={nothing}>
        <Field label={t('reach.mode')} required><Choice label={t('reach.mode')} value={mode} onChange={edit(setMode)} options={options} /></Field>
        {mode === 'domain' && (
          <>
            <Field label={t('reach.name')} hint={t('reach.nameHint', { name: server.name })} required check={() => (fullName.test(name.trim()) ? null : t('reach.nameWrong'))}>
              <TextInput value={name} onChange={edit(setName)} mono autoComplete="off" maxLength={253} />
            </Field>
            <Field label={t('reach.email')} hint={t('reach.emailHint')}><TextInput value={email} onChange={edit(setEmail)} type="email" autoComplete="email" maxLength={254} /></Field>
          </>
        )}
        {mode === 'number' && families.length > 0 && (
          <>
            <Notice>{t('reach.bridge')}</Notice>
            <Field label={t('reach.family')} required><Segmented label={t('reach.family')} value={family} onChange={edit(setFamily)} options={families.map((f) => ({ value: f, label: f === 'v4' ? d.v4[0]! : f === 'v6' ? d.v6[0]! : t('reach.both') }))} /></Field>
            {d.unfixed && <Checkbox checked={fixed} onChange={edit(setFixed)} label={t('reach.fixed')} hint={t('reach.fixedHint', { provider: d.unfixed })} />}
          </>
        )}
        {mode === 'private' && (
          <>
            {usable.length > 0 && <Field label={t('reach.card')} required><Select value={card} onChange={edit(pick)} options={usable.map((n) => ({ value: n.name, label: `${n.name} (${n.addresses.join(', ')})`, hint: n.devices.length ? t('reach.devices', { count: n.devices.length, list: n.devices.slice(0, 5).join(', ') }) : undefined }))} /></Field>}
            {d.nets.filter((n) => n.problem).map((n) => <p key={n.name} className="text-small text-soft"><span className="font-mono">{n.name}</span>: {n.problem!.message}</p>)}
            {net && (
              <>
                <Field label={t('reach.inside')} hint={t('reach.insideHint')}><TextInput value={inside} onChange={edit(setInside)} mono autoComplete="off" maxLength={253} /></Field>
                <Field label={t('reach.source')} required><Choice label={t('reach.source')} value={source} onChange={edit(setSource)} options={([...(net.issues ? ['network'] : []), 'own', 'self'] as const).map((s) => ({ value: s as typeof source, label: t(`reach.sources.${s}`), hint: t(`reach.sourceAbout.${s}`) }))} /></Field>
              </>
            )}
          </>
        )}
        <Field label={t('reach.port')} hint={mode === 'private' ? undefined : t('reach.portHint')} required check={() => { const p = mode === 'private' ? inner : port; return !p || p < (mode === 'private' ? 1024 : 1) || p > 65535 || p === 80 ? t('reach.portWrong') : null; }}>
          {mode === 'private' ? <NumberInput value={inner} onChange={edit(setInner)} min={1024} max={65535} /> : <NumberInput value={port} onChange={edit(setPort)} min={1} max={65535} />}
        </Field>
        {mode !== 'private' && (
          <>
            <Field label={t('reach.who')} required><Segmented label={t('reach.who')} value={who} onChange={edit(setWho)} options={(['anyone', 'list', 'private'] as const).map((w) => ({ value: w, label: t(`reach.visitors.${w}`) }))} /></Field>
            {who === 'list' && <Field label={t('reach.allow')} hint={t(d.now === 'public' ? 'reach.allowHint' : 'reach.allowTunnel')} required check={nets(allow)}><TextArea mono rows={3} value={allow} onChange={edit(setAllow)} /></Field>}
          </>
        )}
        {mode === 'domain' && <Field label={t('reach.proxies')} hint={t('reach.proxiesHint')} check={nets(proxies)}><TextArea mono rows={2} value={proxies} onChange={edit(setProxies)} /></Field>}
        {d.active && <Checkbox checked={keep} onChange={edit(setKeep)} label={t('reach.keep', { address: d.active.origin })} />}
      </Form>
      {plan && <Checked plan={plan} you={d.you} onAdd={() => { const next = [...new Set([...lines(allow), ...d.you])]; setAllow(next.join('\n')); setPlan({ ...plan, allow: next }); }} onBegun={onClose} />}
    </Section>
  );
}

const tones = { ok: 'success', warning: 'warning', stops: 'danger' } as const;

function Checked({ plan, you, onAdd, onBegun }: { plan: Plan; you: string[]; onAdd: () => void; onBegun: () => void }) {
  const t = useT('ins');
  const state = useWish<Findings>('ins.reach.check', plan, { everyMs: 30_000, keep: true });
  const begin = useAction<Plan & { without: boolean }>('ins.reach.begin', {
    invalidate: 'ins.reach.get', onDone: onBegun,
    ask: (i) => ({ title: t('reach.ask', { address: state.data?.origin ?? '' }), body: t(i.without ? 'reach.askWithout' : 'reach.askBody'), verb: t('reach.begin'), keep: t('reach.leave') }),
  });
  const remind = useAction<Record<string, never>, { people: string[] }>('ins.reach.remind', { done: (o) => t('reach.reminded', { count: o.people.length }) });
  return (
    <div className="mt-4">
      <View state={state} skeleton="text">
        {(f) => {
          const stops = f.findings.filter((x) => x.state === 'stops');
          const without = stops.length === 1 && stops[0]!.id === 'list';
          const act = (id: string) => (id === 'people' ? { label: t('reach.remind'), run: () => void remind.run({}) } : id === 'list' && you.length ? { label: t('reach.addMe'), run: onAdd } : helper(id, t, plan.port));
          return (
            <div className="flex flex-col gap-3">
              <h3 className="font-semibold [overflow-wrap:anywhere]">{t('reach.checked', { address: f.origin })}</h3>
              <ul className="flex flex-col gap-2">
                {f.findings.map((x) => (
                  <li key={x.id}>
                    {x.problem ? <Notice tone={tones[x.state]} title={x.problem.message} action={act(x.id)}>{x.id === 'people' ? f.people.join(', ') : x.problem.next}</Notice> : <State tone="success">{t(`reach.fine.${x.id}`)}</State>}
                  </li>
                ))}
              </ul>
              <Form submit={t(without ? 'reach.beginWithout' : 'reach.begin')} danger={without} busy={begin.busy} onSubmit={() => void begin.run({ ...plan, without })} disabledReason={stops.length && !without ? t('reach.solve') : undefined}>
                <p>{t('reach.trialBody')}</p>
              </Form>
            </div>
          );
        }}
      </View>
    </div>
  );
}
