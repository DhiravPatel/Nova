import { ArrowLeft, Check, CircleDashed, CircleX, Plug, UserPlus, Wand } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { useAction, wish, toFault, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { TestConnection } from '@/shared/network';
import { Button, Code, CopyButton, Disclosure, Field, FaultNotice, Form, Notice, NumberInput, Page, PasswordInput, Section, Segmented, Select, Switch, TextArea, TextInput, Toolbar } from '@/ui';
import { LabelField, mayAdmit, ProjectField } from './Overview.tsx';
import type { Connection, ConnectIn, Kind, Label, Overview, Taken, Tested } from './types.ts';
import { kindName, useParams } from './work.tsx';

const ports: Partial<Record<Kind, number>> = { postgresql: 5432, mysql: 3306, mariadb: 3306 };
type Way = 'line' | 'parts' | 'project';

export function ConnectPage({ o }: { o: Overview }) {
  const t = useT('dbs');
  const { p, go } = useParams();
  const old = o.connections.find((c) => c.id === p.edit);
  const found = o.found.find((f) => f.id === p.from);
  const access = found?.access ?? [];
  const [way, setWay] = useState<Way>(old || (found && !access.length) ? 'parts' : access.length ? 'project' : 'line');
  const [pick, setPick] = useState('0');
  const [line, setLine] = useState('');
  const [taken, setTaken] = useState<Taken>();
  const [wrongLine, setWrongLine] = useState<Fault>();
  const [kind, setKind] = useState<Kind>(old?.kind ?? found?.kind ?? 'postgresql');
  const [host, setHost] = useState(old?.host ?? (found ? found.host || '127.0.0.1' : ''));
  const [port, setPort] = useState<number | null>(old?.port ?? found?.port ?? 5432);
  const [database, setDatabase] = useState(old?.database ?? '');
  const [user, setUser] = useState(old?.user ?? '');
  const [password, setPassword] = useState('');
  const [tls, setTls] = useState(old?.tls ?? (found ? 'off' : 'verify'));
  const [ca, setCa] = useState('');
  const [through, setThrough] = useState(!!old?.tunnel);
  const [tunnel, setTunnel] = useState({ host: old?.tunnel?.host ?? '', port: (old?.tunnel?.port ?? 22) as number | null, user: old?.tunnel?.user ?? '', password: '', key: '', hostKey: old?.tunnel?.hostKey ?? '' });
  const [name, setName] = useState(old?.name ?? found?.name ?? '');
  const [label, setLabel] = useState<Label>(old?.label ?? 'production');
  const [project, setProject] = useState(old?.project ?? found?.project ?? '');
  const [tested, setTested] = useState<Tested>();
  const [mark, setMark] = useState('');

  const from = way === 'project' ? access[Number(pick)] : undefined;
  const input = (more: { ca?: string; hostKey?: string; tls?: string } = {}): ConnectIn => ({
    ...(old && { connection: old.id }), name: name.trim() || database.trim() || from?.database || host.trim(), kind,
    host: from?.host ?? host.trim(), port: from?.port ?? port ?? 0, database: from?.database ?? database.trim(), user: from?.user ?? user.trim(), tls: more.tls ?? tls, label,
    ...(password && !from && { password }), ...(way === 'line' && line && { line: line.trim() }), ...(from && { from: { project: from.project, env: from.env, name: from.name } }),
    ...((more.ca ?? ca) && { ca: more.ca ?? ca }), ...(project && { project }),
    ...(through && { tunnel: { host: tunnel.host.trim(), port: tunnel.port ?? 22, user: tunnel.user.trim(), hostKey: more.hostKey ?? tunnel.hostKey, ...(tunnel.password && { password: tunnel.password }), ...(tunnel.key && { key: tunnel.key }) } }),
  });
  /** Everything that decides whether a test is still true. Name, label and project do not. */
  const sign = (i: ConnectIn) => JSON.stringify({ ...i, name: '', label: '', project: '' });
  const test = useAction<ConnectIn, Tested>('databases.test', { faults: 'inline', onDone: (r, i) => { setTested(r); setMark(sign(i)); } });
  const save = useAction<ConnectIn, { connection: Connection }>('databases.connect', { faults: 'inline', invalidate: 'databases.overview', done: (r) => t(old ? 'connect.changed' : 'connect.done', { name: r.connection.name }), onDone: (r) => go({ db: r.connection.id }) });
  const fresh = tested && mark === sign(input()) ? tested : undefined;
  const good = !!fresh && !fresh.failure && !!fresh.hello;
  const apart = async () => {
    if (!line.trim()) return;
    setWrongLine(undefined);
    try {
      const r = await wish<Taken>('databases.take', { text: line.trim() }, { reading: true });
      setTaken(r); setKind(r.kind); setHost(r.host); setPort(r.port); setDatabase(r.database); setUser(r.user); setTls(r.tls || 'verify');
      if (!name) setName(r.database || r.host);
    } catch (e) {
      setTaken(undefined);
      setWrongLine(toFault(e));
    }
  };
  const field = test.fault?.data?.['field'] ?? save.fault?.data?.['field'] ?? fresh?.failure?.data?.['field'];
  const parts = way === 'parts' || (way === 'line' && taken);
  return (
    <Page padded toolbar={<Toolbar label={t('connect.title')}><Button icon={ArrowLeft} onClick={() => go(old ? { db: old.id } : {})}>{t('back')}</Button><h1 className="font-semibold">{old ? t('connect.editTitle', { name: display(old.name) }) : t('connect.title')}</h1></Toolbar>}>
      <div className="mx-auto max-w-2xl">
        {found && !access.length && mayAdmit(found) && <div className="mb-4"><Notice title={t('home.noAccess', { kind: kindName(t, found.kind) })} action={{ label: t('admit.open'), icon: UserPlus, run: () => go({ admit: found.id }) }}>{t('connect.admitHint')}</Notice></div>}
        <Form submit={good ? t(old ? 'connect.save' : 'connect.verb') : t('connect.test')} busy={test.busy || save.busy} fault={test.fault ?? save.fault} onCancel={() => go(old ? { db: old.id } : {})}
          onSubmit={async () => {
            if (way === 'line' && !taken) return apart();
            if (good) await save.run(input());
            else await test.run(input());
          }}>
          <Segmented<Way> label={t('connect.how')} value={way} onChange={setWay} options={[...(access.length ? [{ value: 'project' as const, label: t('connect.fromProject') }] : []), { value: 'line', label: t('connect.oneLine') }, { value: 'parts', label: t('connect.parts') }]} />
          {way === 'project' && <Field label={t('connect.variable')} hint={t('connect.variableHint')} required><Select label={t('connect.variable')} value={pick} onChange={setPick} options={access.map((a, i) => ({ value: String(i), label: `${a.projectName}: ${a.name}`, hint: `${a.user}@${a.host}:${a.port}/${a.database}` }))} /></Field>}
          {way === 'line' && (
            <>
              <Field label={t('connect.line')} hint={<Code>{t('connect.lineExample')}</Code>} required error={wrongLine && `${wrongLine.message} ${wrongLine.next ?? ''}`}><PasswordInput autoComplete="off" value={line} onChange={(v) => { setLine(v); setTaken(undefined); }} onEnter={apart} /></Field>
              {!taken && <div><Button icon={Wand} onClick={apart}>{t('connect.apart')}</Button></div>}
              {taken && <p role="status" className="text-soft">{t(taken.hasPassword ? 'connect.takenPassword' : 'connect.taken')}</p>}
            </>
          )}
          {parts && (
            <>
              <Field label={t('connect.kind')} required><Select<Kind> label={t('connect.kind')} value={kind} onChange={(k) => { if (!port || port === ports[kind]) setPort(ports[k] ?? null); setKind(k); }} options={(['postgresql', 'mysql', 'mariadb'] as const).map((value) => ({ value, label: kindName(t, value) }))} /></Field>
              <div className="grid gap-4 @md:grid-cols-[1fr_8rem]">
                <Field label={t('connect.host')} required error={field === 'host' ? t('connect.look') : undefined}><TextInput mono value={host} onChange={(v) => setHost(v)} /></Field>
                <Field label={t('connect.port')} required check={() => (port === null || (port > 0 && port < 65536 && Number.isInteger(port)) ? null : t('connect.portWrong'))}><NumberInput value={port} onChange={setPort} min={1} max={65535} /></Field>
              </div>
              <Field label={t('connect.database')} required><TextInput mono value={database} onChange={setDatabase} /></Field>
              <Field label={t('connect.user')} required hint={label === 'production' ? t('connect.readAdvice') : undefined}><TextInput mono autoComplete="off" value={user} onChange={setUser} /></Field>
              {!(way === 'line' && taken?.hasPassword) && <Field label={t('connect.password')} hint={old ? t('connect.passwordStays') : undefined} error={field === 'password' ? t('connect.passwordWrong') : undefined}><PasswordInput autoComplete="new-password" value={password} onChange={setPassword} /></Field>}
              <Field label={t('connect.tls')} required><Select label={t('connect.tls')} value={tls} onChange={setTls} options={(['verify', 'on', 'off'] as const).map((value) => ({ value, label: t(`tls.${value}`), hint: t(`tls.${value}Hint`) }))} /></Field>
              <Switch label={t('tunnel.use')} hint={t('tunnel.useHint')} checked={through} onChange={setThrough} />
              {through && (
                <fieldset className="flex flex-col gap-4 border-l-2 border-line pl-4">
                  <legend className="sr-only">{t('tunnel.use')}</legend>
                  <Field label={t('tunnel.host')} required><TextInput mono value={tunnel.host} onChange={(host) => setTunnel({ ...tunnel, host, hostKey: '' })} /></Field>
                  <Field label={t('tunnel.port')} required><NumberInput value={tunnel.port} onChange={(port) => setTunnel({ ...tunnel, port, hostKey: '' })} min={1} max={65535} /></Field>
                  <Field label={t('tunnel.user')} required><TextInput mono autoComplete="off" value={tunnel.user} onChange={(user) => setTunnel({ ...tunnel, user })} /></Field>
                  <Field label={t('tunnel.password')} hint={old?.tunnel ? t('connect.passwordStays') : t('tunnel.passwordHint')}><PasswordInput autoComplete="new-password" value={tunnel.password} onChange={(password) => setTunnel({ ...tunnel, password })} /></Field>
                  <Field label={t('tunnel.key')}><TextArea mono rows={3} value={tunnel.key} onChange={(key) => setTunnel({ ...tunnel, key })} /></Field>
                </fieldset>
              )}
              <Disclosure title={t('connect.ownCertificate')} open={!!ca}><Field label={t('connect.ca')} hint={t('connect.caHint')}><TextArea mono rows={4} value={ca} onChange={setCa} /></Field></Disclosure>
            </>
          )}
          {(way !== 'line' || taken) && (
            <>
              <LabelField value={label} onChange={setLabel} />
              <Field label={t('connect.name')} hint={t('connect.nameHint')}><TextInput value={name} onChange={setName} /></Field>
              {o.projects.length > 0 && <ProjectField o={o} value={project} onChange={setProject} />}
            </>
          )}
          {fresh && <Result r={fresh} label={label} busy={test.busy} reach={through ? { target: tunnel.host, port: tunnel.port } : { target: from?.host ?? host, port: from?.port ?? port }}
            onHostKey={(hostKey) => { setTunnel({ ...tunnel, hostKey }); void test.run(input({ hostKey })); }}
            onCertificate={(ca) => { setCa(ca); setTls('verify'); void test.run(input({ ca, tls: 'verify' })); }}
            onAnyway={() => save.run({ ...input(), anyway: true })} />}
        </Form>
      </div>
    </Page>
  );
}

const icons = { ok: Check, failed: CircleX, skipped: CircleDashed };
/** The way to the database, one step after another. The first that fails is explained. */
export function Result({ r, label, busy, reach, onHostKey, onCertificate, onAnyway }: { r: Tested; label: Label; busy: boolean; /** What the server itself connects to. */ reach?: { target: string; port: number | null }; onHostKey: (key: string) => void; onCertificate: (pem: string) => void; onAnyway: () => void }) {
  const t = useT('dbs');
  const failed = r.steps.find((s) => s.state === 'failed');
  const askHost = !!r.hostKey && failed?.name === 'via';
  const askCertificate = !!r.certificate;
  return (
    <Section title={t('test.title')}>
      <ol className="mb-4 flex flex-col gap-1.5" aria-label={t('test.title')}>
        {r.steps.map((s) => {
          const Icon = icons[s.state];
          return (
            <li key={s.name} className="flex flex-wrap items-baseline gap-x-2">
              <Icon size={16} aria-hidden className={`self-center ${s.state === 'ok' ? 'text-success' : s.state === 'failed' ? 'text-danger' : 'text-soft'}`} />
              <span className="font-semibold">{t(`test.step.${s.name}`)}</span><span className="text-soft">{t(`test.${s.state}`)}</span>
              {s.detail && <span className="text-small text-soft [overflow-wrap:anywhere]">{display(s.detail)}</span>}
            </li>
          );
        })}
      </ol>
      {askHost ? (
        <Notice tone="warning" title={t('test.hostKey')}>
          <p>{t('test.hostKeyBody')}</p>
          <p className="my-2 flex items-center gap-1"><Code>{r.fingerprint ?? r.hostKey}</Code><CopyButton text={r.fingerprint ?? r.hostKey!} /></p>
          <Button small busy={busy} onClick={() => onHostKey(r.hostKey!)}>{t('test.hostKeySame')}</Button>
        </Notice>
      ) : askCertificate ? (
        <Notice tone="warning" title={r.failure?.message ?? t('test.certificate')}>
          <p>{t('test.certificateBody')}</p>
          <p className="my-2 flex items-center gap-1"><Code>{r.fingerprint}</Code><CopyButton text={r.fingerprint ?? ''} /></p>
          <Button small busy={busy} onClick={() => onCertificate(r.certificate!)}>{t('test.certificateSame')}</Button>
        </Notice>
      ) : r.failure ? (
        <div className="flex flex-col gap-2">
          <FaultNotice fault={r.failure} />
          {failed && <p className="text-soft">{t(`test.why.${failed.name}`)}</p>}
          <div className="flex flex-wrap gap-2"><Button variant="quiet" onClick={onAnyway}>{t('connect.anyway')}</Button>{reach && <TestConnection small={false} {...reach} />}</div>
        </div>
      ) : (
        <div className="flex flex-col gap-3">
          <Notice tone="success" title={t('test.works', { kind: kindName(t, r.hello?.kind ?? ''), version: r.hello?.version ?? '' })}>{t(`account.${r.account || 'unknown'}`)}</Notice>
          {((label === 'production' && r.account !== 'read') || r.advice.includes('read-only')) && <Notice title={t('test.readOnly')}>{t('test.readOnlyBody')}</Notice>}
          {r.advice.filter((a) => a !== 'read-only').map((a) => <Notice key={a} tone="warning">{t(t.has(`advice.${a}`) ? `advice.${a}` : 'advice.other')}</Notice>)}
          <p className="flex items-center gap-2 text-small text-soft"><Plug size={14} aria-hidden />{t('test.five')}</p>
        </div>
      )}
    </Section>
  );
}
