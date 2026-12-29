import { Copy, Download, Printer } from 'lucide-react';
import { useState } from 'react';
import { copyText, saveText } from '@/sdk/files.ts';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { cx, useCore } from './base.ts';
import { Button } from './button.tsx';
import { Field, Form, TextInput } from './forms.tsx';
import { Notice } from './states.tsx';

/** A QR code from rows of 0 and 1. Always dark on light, because cameras need that. */
export function QrCode({ rows, label }: { rows: string[]; label?: string }) {
  const c = useCore();
  const n = rows.length;
  const path = rows.map((r, y) => [...r.matchAll(/1+/g)].map((m) => `M${m.index} ${y}h${m[0].length}v1h-${m[0].length}z`).join('')).join('');
  return (
    <svg role="img" aria-label={label ?? c('qr')} viewBox={`-4 -4 ${n + 8} ${n + 8}`} shapeRendering="crispEdges" className="size-48 shrink-0 rounded-md">
      <rect x={-4} y={-4} width={n + 8} height={n + 8} fill="#fff" /><path d={path} fill="#000" />
    </svg>
  );
}

/**
 * Ten new recovery codes: save them, then type one back. The codes live only in
 * this view; whoever shows it must keep it open until onSaved has been called.
 */
export function RecoveryCodes({ codes, server, password, only, check, onSaved, onLater }: {
  codes: string[]; server: string;
  /** False: the person has no password, without which the codes are of no use. */
  password: boolean;
  /** The only Owner of the server. */
  only?: boolean;
  /** Sends the typed code to the server; throws a fault if it is not one of them. */
  check: (code: string) => Promise<unknown>;
  onSaved: () => unknown;
  onLater?: () => unknown;
}) {
  const c = useCore();
  const [typed, setTyped] = useState('');
  const [fault, setFault] = useState<Fault | null>(null);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const title = c('codes.file', { server });
  const send = async () => {
    setBusy(true);
    setFault(null);
    try {
      await check(typed);
      await onSaved();
    } catch (e) {
      setFault(toFault(e));
    }
    setBusy(false);
  };
  return (
    <div className="flex flex-col gap-4">
      <p>{c('codes.why')} {c('codes.once')}</p>
      {!password && <Notice tone="warning">{c('codes.noPassword')}</Notice>}
      {only && <Notice>{c('codes.only')}</Notice>}
      <div data-print="" className="rounded-md border border-line bg-sunken p-4">
        <p className="mb-2 hidden font-semibold print:block">{title}</p>
        <ul aria-label={c('codes.list')} className="grid grid-cols-1 gap-x-6 gap-y-1 font-mono text-read min-[24rem]:grid-cols-2">{codes.map((x) => <li key={x}>{x}</li>)}</ul>
      </div>
      <div className="flex flex-wrap gap-2">
        <Button icon={Download} onClick={() => saveText(`nova-recovery-codes-${server.replace(/[^\w.-]+/g, '-')}.txt`, `${title}\n\n${codes.join('\n')}\n`)}>{c('codes.download')}</Button>
        <Button icon={Printer} onClick={() => print()}>{c('codes.print')}</Button>
        <Button icon={Copy} onClick={async () => setCopied(await copyText(codes.join('\n')))}>{c('codes.copy')}</Button>
      </div>
      <p role="status" className={cx('text-small text-soft', !copied && 'sr-only')}>{copied && c('codes.copied')}</p>
      <Form submit={c('codes.confirm')} busy={busy} onSubmit={send} fault={fault} onCancel={onLater} cancel={c('codes.later')}>
        <Field label={c('codes.check')} hint={c('codes.checkHint')} required><TextInput value={typed} onChange={setTyped} mono autoComplete="off" /></Field>
      </Form>
    </div>
  );
}
