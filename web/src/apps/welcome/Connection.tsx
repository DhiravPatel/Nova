import { useState } from 'react';
import { useT } from '@/i18n';
import { useCan, useMe, useWish } from '@/sdk';
import { Button, Code, CodeBlock, Disclosure, Field, KeyValue, Notice, NumberInput, Page, Section, Select, TextInput, View } from '@/ui';
import Reach from './reach/Reach.tsx';

export interface Facts { mode: string; address: string; addresses: string[]; hostName: string; sshPort: number; port: number; previews: number; account: string; hostKeys: { kind: string; fingerprint: string }[] }
type Computer = 'windows' | 'macos' | 'linux';

function computer(): Computer {
  const s = navigator.userAgent;
  return /Windows/.test(s) ? 'windows' : /Mac/.test(s) ? 'macos' : 'linux';
}
/** Only what belongs into an address or a name; the rest could change the command. */
const plain = (s: string) => s.replace(/[^\w.:@%-]/g, '').replace(/^-+/, '');

export default function Connection() {
  const facts = useWish<Facts>('ins.connection.get', {});
  const may = useCan('server.connection');
  return <Page padded>{may && <div className="mx-auto mb-6 max-w-2xl"><Reach /></div>}<View state={facts} skeleton="text">{(f) => <Tunnel f={f} />}</View></Page>;
}

function Tunnel({ f }: { f: Facts }) {
  const t = useT('ins');
  const { server } = useMe();
  const here = /^(localhost|127\.|\[::1\])/.test(location.hostname) && Number(location.port) >= 1024 ? Number(location.port) : f.port;
  const [os, setOs] = useState(computer);
  const [local, setLocal] = useState<number | null>(here);
  const [taken, setTaken] = useState(0);
  const [address, setAddress] = useState(f.address);
  const [account, setAccount] = useState(f.account);
  const port = local && local >= 1024 && local <= 65535 ? local : here;
  const to = plain(address) || '<address>';
  const who = plain(account) || '<account>';
  const other = f.sshPort === 22 ? '' : `-p ${f.sshPort} `;
  const name = `nova-${server.name.toLowerCase().replace(/[^a-z0-9.-]+/g, '-')}`;
  const command = `ssh -N -L ${port}:127.0.0.1:${f.port} -L ${f.previews}:127.0.0.1:${f.previews} ${other}${who}@${to}`;
  const entry = [`Host ${name}`, `  HostName ${to}`, `  User ${who}`, ...(f.sshPort === 22 ? [] : [`  Port ${f.sshPort}`]), `  LocalForward ${port} 127.0.0.1:${f.port}`, `  LocalForward ${f.previews} 127.0.0.1:${f.previews}`, '  ExitOnForwardFailure yes', '  ServerAliveInterval 15'].join('\n');
  return (
    <div className="mx-auto max-w-2xl">
      <Section title={t('connection.title')} description={t('connection.body')}>
        <div className="grid gap-4 sm:grid-cols-2">
          <Field label={t('connection.computer')} required><Select value={os} onChange={setOs} options={(['windows', 'macos', 'linux'] as const).map((v) => ({ value: v, label: t(`connection.${v}`) }))} /></Field>
          <Field label={t('connection.port')} hint={t('connection.portHint')} required check={() => (local === null || local < 1024 || local > 65535 ? t('connection.portCheck') : null)}>
            <NumberInput value={local} onChange={(v) => { setLocal(v); setTaken(0); }} min={1024} max={65535} />
          </Field>
          <Field label={t('connection.address')} hint={t('connection.addressHint', { found: f.address ? 'yes' : 'no' })} required><TextInput value={address} onChange={setAddress} mono autoComplete="off" /></Field>
          <Field label={t('connection.account')} required><TextInput value={account} onChange={setAccount} mono autoComplete="off" /></Field>
        </div>
        <p className="mt-4 mb-2">{t('connection.where', { computer: os })}</p>
        <CodeBlock label={t('connection.command')} text={command} wrap />
        <p className="mt-2 text-small text-soft">{t('connection.explain', { local: String(port) })}</p>
        <p className="mt-2 text-small text-soft">{t('connection.previews', { gate: String(f.previews) })}</p>
        <div className="mt-2"><Button small onClick={() => { setTaken(port); setLocal(port + 1 > 65535 ? 1024 : port + 1); }}>{t('connection.taken')}</Button></div>
        {taken > 0 && <div className="mt-2"><Notice>{t('connection.takenDone', { port: String(taken), next: String(port) })}</Notice></div>}
        <p className="mt-4 mb-2">{t('connection.open')}</p>
        <CodeBlock label={t('connection.openName')} text={`http://localhost:${port}`} />
      </Section>
      <Section title={t('connection.saved')} description={t('connection.savedBody', { file: os === 'windows' ? '%USERPROFILE%\\.ssh\\config' : '~/.ssh/config' })}>
        <CodeBlock label={t('connection.entry')} text={entry} />
        <p className="mt-3 mb-1">{t('connection.short')}</p>
        <CodeBlock label={t('connection.short')} text={`ssh -N ${name}`} />
      </Section>
      {f.hostKeys.length > 0 && (
        <Disclosure title={t('connection.keys')}>
          <p className="text-soft">{t('connection.keysBody')}</p>
          <KeyValue items={f.hostKeys.map((k) => ({ label: k.kind, value: <Code>{k.fingerprint}</Code>, copy: k.fingerprint }))} />
        </Disclosure>
      )}
    </div>
  );
}
