import { MonitorUp } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, openApp, useWish } from '@/sdk';
import { Button, CodeBlock, Dialog, Disclosure, Field, Notice, Select, TextInput, View } from '@/ui';

export interface Desktop { account: string; host?: string; port: number; path: string; name: string; ssh: 'open' | 'private' | 'closed' | 'unknown' }
const LAST = 'nova.editor.desktop';
/** The names are brands and the same in every language. */
export const editors = { vscode: 'Visual Studio Code', vscodium: 'VSCodium', cursor: 'Cursor', windsurf: 'Windsurf', zed: 'Zed', jetbrains: 'JetBrains Gateway' } as const;
export type Editor = keyof typeof editors;
const hostRule = /^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?|[0-9A-Fa-f:]{2,45})$/;
/** Only checked names get into the link and the entry. */
export const fits = (host: string): boolean => host.length < 254 && hostRule.test(host);

/** Each part is encoded, so a strange name can never add another part to the link. */
export function linkOf(e: Editor, d: Desktop, host: string): string {
  const path = d.path.split('/').map(encodeURIComponent).join('/');
  const at = host.includes(':') ? `[${host}]` : host;
  const who = encodeURIComponent(d.account);
  const port = d.port === 22 ? '' : `:${d.port}`;
  if (e === 'zed') return `zed://ssh/${who}@${at}${port}${path}`;
  if (e === 'jetbrains') return `jetbrains-gateway://connect#type=ssh&deploy=false&host=${encodeURIComponent(host)}&port=${d.port}&user=${who}&projectPath=${encodeURIComponent(d.path)}`;
  return `${e}://vscode-remote/ssh-remote+${who}@${at}${port}${path}`;
}
/** One word without blanks, whatever the project is called. */
export const entryName = (name: string): string => `nova-${name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'server'}`;
export const entryOf = (d: Desktop, host: string): string => [`Host ${entryName(d.name)}`, `  HostName ${host}`, `  User ${d.account.replace(/[^A-Za-z0-9._-]/g, '')}`, `  Port ${Number(d.port) || 22}`].join('\n') + '\n';

/** EDT-17: hands the folder to an editor on the computer of the person. That connection is not part of NOVA. */
export function DesktopDialog({ root, onClose }: { root: string; onClose: () => void }) {
  const t = useT('edt');
  const state = useWish<Desktop>('editor.desktop', { path: root });
  return (
    <Dialog open onClose={onClose} title={t('desktop.title')} description={t('desktop.about')}>
      <View state={state}>{(d) => <Ways d={d} />}</View>
    </Dialog>
  );
}
function Ways({ d }: { d: Desktop }) {
  const t = useT('edt');
  const [kind, setKind] = useState<Editor>(() => { try { const k = localStorage.getItem(LAST); return k && Object.hasOwn(editors, k) ? (k as Editor) : 'vscode'; } catch { return 'vscode'; } });
  const [host, setHost] = useState(d.host ?? '');
  const [quiet, setQuiet] = useState(false);
  const wait = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(wait.current), []);
  const good = fits(host.trim());
  const open = () => {
    try { localStorage.setItem(LAST, kind); } catch { /* for this visit only */ }
    setQuiet(false);
    clearTimeout(wait.current);
    // A program that opens takes the keyboard away from this page.
    const left = () => clearTimeout(wait.current);
    window.addEventListener('blur', left, { once: true });
    wait.current = setTimeout(() => { window.removeEventListener('blur', left); setQuiet(true); }, 2500);
    const a = document.createElement('a');
    a.href = linkOf(kind, d, host.trim());
    a.click();
  };
  const closed = d.ssh === 'closed' || d.ssh === 'private';
  return (
    <div className="flex flex-col gap-4">
      {closed && <Notice tone="warning" title={t(d.ssh === 'closed' ? 'desktop.closed' : 'desktop.private')} action={can('security.read') ? { label: t('desktop.security'), run: () => openApp('security') } : undefined}>{t('desktop.closedBody')}</Notice>}
      <Field label={t('desktop.editor')} required><Select value={kind} onChange={setKind} options={(Object.keys(editors) as Editor[]).map((v) => ({ value: v, label: editors[v] }))} /></Field>
      <Field label={t('desktop.host')} hint={t('desktop.hostHint')} required error={host && !good ? t('desktop.hostWrong') : undefined}><TextInput mono value={host} onChange={setHost} /></Field>
      <div><Button variant="primary" icon={MonitorUp} disabledReason={good ? undefined : t('desktop.hostFirst')} onClick={open}>{t('desktop.open', { name: editors[kind] })}</Button></div>
      {quiet && <Notice tone="warning" title={t('desktop.nothing')}>{t(kind === 'jetbrains' ? 'desktop.nothingGateway' : kind === 'zed' ? 'desktop.nothingZed' : 'desktop.nothingCode', { name: editors[kind] })}</Notice>}
      {good && (
        <Disclosure title={t('desktop.hand')} open={quiet}>
          <p className="mb-2 text-soft">{t('desktop.handBody', { path: d.path, name: entryName(d.name) })}</p>
          <CodeBlock label={t('desktop.entry')} text={entryOf(d, host.trim())} />
        </Disclosure>
      )}
      <p className="text-small text-soft">{t('desktop.note')}</p>
    </div>
  );
}
