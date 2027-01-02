import { useCallback, useEffect, useState, type ReactNode } from 'react';
import { ExternalLink, SquarePen } from 'lucide-react';
import { useT, type T } from '@/i18n';
import { format, listApps, openApp, useWindow, useWish, wish, type Fault } from '@/sdk';
import { display } from '@/shared/names';
import { Button, FaultNotice, Notice, State, type Act } from '@/ui';
import type { Address, AddressState, Broken, Certificate, Gate, Overview, Seen, Server, Target } from './types.ts';

export const live = ['domain.*', 'route.*', 'certificate.*', 'address.*', 'proxy.*', 'project.*', 'container.*', 'app.*', 'release.*'];
export const useOverview = () => useWish<Overview>('domains.overview', {}, { on: live, keep: true });
/** A web server in a container is only looked at: its settings are not on this server. */
export const inContainer = (s: Pick<Server, 'config'>) => (s.config.startsWith('container ') ? s.config.slice(10) : '');
export const has = (app: string) => listApps().some((a) => a.id === app);
/** What a change of one address makes old. */
export const reads = ['domains.overview', 'domains.get', 'domains.versions', 'domains.routes.look', 'domains.redirects.find'];

export const parts = ['overview', 'dns', 'routes', 'redirects', 'certificate', 'protection', 'traffic', 'versions'] as const;
export type Part = (typeof parts)[number];
export interface Params {
  [key: string]: unknown;
  tab?: string; address?: string; part?: string; search?: string; connect?: boolean; project?: string; service?: string; container?: string; port?: number; app?: string; env?: string; from?: string; period?: string;
}
export function useParams() {
  const w = useWindow();
  const { setParams } = w;
  /** Goes to another place. Everything that is not named is forgotten. */
  const go = useCallback((to: Params, o?: { replace?: boolean }) => setParams({ tab: undefined, address: undefined, part: undefined, search: undefined, connect: undefined, project: undefined, service: undefined, container: undefined, port: undefined, app: undefined, env: undefined, from: undefined, period: undefined, ...to }, o), [setParams]);
  return { p: w.params as Params, set: setParams as (p: Params, o?: { replace?: boolean }) => void, go };
}

const stateTone = { waiting: 'warning', preparing: 'busy', works: 'success', failing: 'danger', off: 'off' } as const satisfies Record<AddressState, string>;
export function StateMark({ a }: { a: Address }) {
  const t = useT('dom');
  if (a.notice !== 'none' && a.state === 'works') return <State tone="info">{t(`notice.state.${a.notice}`)}</State>;
  return <State tone={stateTone[a.state]}>{t(`state.${a.state}`)}</State>;
}

const certTone = { requested: 'busy', valid: 'success', due: 'warning', failing: 'danger', expired: 'danger', replaced: 'off' } as const satisfies Record<Certificate['state'], string>;
export function CertificateMark({ c }: { c?: Certificate }) {
  const t = useT('dom');
  if (!c) return <State tone="off">{t('certificate.none')}</State>;
  return <State tone={certTone[c.state]}>{c.state === 'valid' ? t('certificate.until', { date: format.date(c.end) }) : t(`certificate.state.${c.state}`)}</State>;
}
const seenTone = { answers: 'success', silent: 'danger', unknown: 'neutral' } as const satisfies Record<Seen['state'], string>;
export function SeenMark({ seen }: { seen: Seen }) {
  const t = useT('dom');
  if (seen.notice) return <State tone={seen.notice === 'missing' ? 'danger' : 'info'}>{t(`seen.notice.${seen.notice}`)}</State>;
  return <State tone={seenTone[seen.state]}>{t(`seen.${seen.state}`)}</State>;
}
export const gateName = (t: T, k: Gate) => t(`protection.kind.${k}`);
export const serverName = (t: T, k: string | undefined) => (k && t.has(`server.${k}`) ? t(`server.${k}`) : (k ?? ''));

/** "Application web of shop", "Folder /srv/www": what a target is, in words. */
export function targetWords(t: T, x: Target, seen?: Seen): string {
  const v = { name: display(x.service || x.container || ''), project: display(seen?.projectName || x.project || ''), port: String(x.port ?? ''), folder: display(x.folder ?? ''), to: display(x.to ?? '') };
  // The server leaves out the names of projects that this person may not see.
  if (x.kind === 'app' && !x.project || x.kind === 'release' && !x.app && !seen?.notice) return t('target.words.hidden');
  if (x.kind === 'release') return seen?.notice === 'missing' ? t('target.words.releaseGone') : t('target.words.release', { name: display(seen?.label || x.app || '') });
  return t(`target.words.${x.kind}`, v);
}

export const urlOf = (a: Pick<Address, 'name' | 'certificate'>) => `${a.certificate && a.certificate.state !== 'requested' ? 'https' : 'http'}://${a.name}`;
export function OpenAddress({ a, small }: { a: Address; small?: boolean }) {
  const t = useT('dom');
  return <Button small={small} icon={ExternalLink} onClick={() => window.open(urlOf(a), '_blank', 'noopener,noreferrer')}>{t('address.visit')}</Button>;
}

/** Shows a file of the web server at its line. Without the editor only the place is named. */
export function FilePlace({ file, line, label }: { file: string; line?: number; label?: string }) {
  const t = useT('dom');
  const words = line ? t('file.line', { file: display(file), line: String(line) }) : display(file);
  // A container is no file: "container proxy-1".
  if (!has('editor') || !file.startsWith('/')) return <span className="font-mono [overflow-wrap:anywhere]">{words}</span>;
  return (
    <span className="inline-flex max-w-full flex-wrap items-center gap-2"><span className="min-w-0 font-mono [overflow-wrap:anywhere]">{words}</span>
      <Button small icon={SquarePen} aria-label={label ?? t('file.openName', { file: words })} onClick={() => openApp('editor', { path: file, line: line || undefined })}>{t('file.open')}</Button></span>
  );
}

/** DOM-10-E2: the web server's own settings are broken, with the place. */
export function BrokenNotice({ server, broken }: { server: Pick<Server, 'kind'>; broken: Broken }) {
  const t = useT('dom');
  return (
    <Notice tone="danger" title={t('broken.title', { server: serverName(t, server.kind) })}>
      <p>{t('broken.body')}</p>
      <p className="my-1 font-mono text-small [overflow-wrap:anywhere]">{display(broken.text)}</p>
      <FilePlace file={broken.file} line={broken.line} />
    </Notice>
  );
}

/** A Caddy that was here before follows links, so whoever may write in a folder that it shows can reach its private keys. */
export function OpenFolders({ s }: { s: Pick<Server, 'open'> }) {
  const t = useT('dom');
  if (!s.open?.length) return null;
  return (
    <Notice tone="warning" title={t('found.open')}>
      <p>{t('found.openBody')}</p>
      <ul className="mt-1 font-mono text-small [overflow-wrap:anywhere]">{s.open.map((x) => <li key={x.folder}>{display(x.folder)}</li>)}</ul>
    </Notice>
  );
}

/** A problem that the server has noted at an address or a certificate. `act` is the step that helps. */
export function ProblemNotice({ fault, act, children }: { fault: Fault; act?: Act; children?: ReactNode }) {
  const t = useT('dom');
  const again = typeof fault.data?.['again'] === 'string' ? fault.data['again'] : '';
  const allowed = Array.isArray(fault.data?.['allowed']) ? (fault.data['allowed'] as unknown[]).filter((x): x is string => typeof x === 'string') : [];
  const at = typeof fault.data?.['name'] === 'string' ? fault.data['name'] : '';
  return (
    <div className="flex flex-col gap-2">
      <FaultNotice fault={fault} />
      {again && <p>{t('certificate.again', { time: format.dateTime(again) })}</p>}
      {allowed.map((r, i) => <p key={i} className="font-mono text-small [overflow-wrap:anywhere]">{`${display(at)} CAA 0 issue "${display(r)}"`}</p>)}
      {children}
      {act && <div><Button icon={act.icon} onClick={() => void act.run()}>{act.label}</Button></div>}
    </div>
  );
}

/** A value that has been still for a moment, so that not every letter asks the server. */
export function useCalm<V>(value: V, ms = 400): V {
  const [calm, setCalm] = useState(value);
  useEffect(() => {
    const timer = setTimeout(() => setCalm(value), ms);
    return () => clearTimeout(timer);
  }, [value, ms]);
  return calm;
}

/** Tidies what people paste: "https://Shop.Example/start" is shop.example. Null if it is no full name. */
export function tidyName(text: string): { name: string; shown: string; www: boolean } | null {
  let s = text.trim().replace(/^[a-z][a-z0-9+.-]*:\/\//i, '').replace(/[/?#].*$/, '').replace(/:\d+$/, '').replace(/\.+$/, '');
  if (!s || /[\s@\\%_*]/.test(s)) return null;
  s = s.toLowerCase();
  let name: string;
  try {
    name = new URL(`http://${s}`).hostname;
  } catch {
    return null;
  }
  const ok = name.length <= 253 && name.includes('.') && name.split('.').every((l) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(l)) && !/^\d+$/.test(name.split('.').at(-1)!);
  if (!ok) return null;
  const www = name.startsWith('www.') && name.split('.').length > 2;
  return www ? { name: name.slice(4), shown: s.slice(4), www } : { name, shown: s, www };
}

/** A path as routes and redirects take it, or what is wrong with it as a key of a text. */
export function pathProblem(path: string): string | null {
  if (!path.startsWith('/')) return 'path.slash';
  if (/[\s?#\\"'`{};$]/.test(path) || /[\u0000-\u001f\u007f]/.test(path) || path.includes('//') || /(^|\/)\.\.?(\/|$)/.test(path)) return 'path.signs';
  return null;
}
/** Paste of "https://shop.example/old" becomes "/old". */
export const tidyPath = (text: string) => { const s = text.trim(); const m = /^https?:\/\/[^/]+(\/[^?#]*)?/i.exec(s); return m ? (m[1] ?? '/') : s; };

/** The way back for a change that asks for a confirmation: the person has just confirmed the same object. */
export const back = (action: string, input: unknown, object: string) => () => wish(action, input, { confirm: { object } });

/** Host and port that the entrance connects to, if the target has one. A folder or a page of NOVA has none. */
export const reachOf = (s: Seen) => (!s.notice && /^[^\s/]+:\d+$/.test(s.address ?? '') ? s.address : undefined);
