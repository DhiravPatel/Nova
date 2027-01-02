import { Circle, Download, Eye, ShieldAlert } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { download, format, notify, openChannel, toFault, useAction, useWish, type Fault } from '@/sdk';
import type { ShellInfo } from '@/shared/terminal';
import { Bytes, Button, CodeBlock, Dialog, DialogView, Field, Form, NumberInput, Popover, Switch, Table, TextInput, Time, View, type Column } from '@/ui';

interface Look { reasonNeeded: boolean; production: boolean; record: boolean; fixed: boolean; until?: string; open?: string }

/** Root for a purpose and a period (TRM-09). The server asks for the typed word and the identity. */
export function Elevate({ onOpen, onShow, onClose }: { onOpen: (i: ShellInfo) => void; onShow: (id: string) => void; onClose: () => void }) {
  const t = useT('trm');
  const look = useWish<Look>('terminal.elevate.look');
  return (
    <Dialog open onClose={onClose} title={t('root.title')} description={t('root.about')}>
      <DialogView state={look}>
        {(l) => l.open ? (
          <div className="flex flex-col items-start gap-3"><p>{t('root.one')}</p><Button variant="primary" onClick={() => onShow(l.open!)}>{t('root.go')}</Button></div>
        ) : <ElevateForm look={l} onOpen={onOpen} onClose={onClose} />}
      </DialogView>
    </Dialog>
  );
}

function ElevateForm({ look: l, onOpen, onClose }: { look: Look; onOpen: (i: ShellInfo) => void; onClose: () => void }) {
  const t = useT('trm');
  const [minutes, setMinutes] = useState<number | null>(15);
  const [reason, setReason] = useState('');
  const [record, setRecord] = useState(l.record);
  const open = useAction<Record<string, unknown>, ShellInfo>('terminal.elevate', {
    faults: 'inline', invalidate: 'terminal.elevate.look', onDone: onOpen,
    ask: () => ({ title: t('root.askTitle'), body: t('root.askBody', { count: minutes ?? 15 }), verb: t('root.verb'), keep: t('root.keep') }),
  });
  const ok = minutes !== null && minutes >= 5 && minutes <= 120;
  return (
    <Form submit={t('root.verb')} busy={open.busy} fault={open.fault} onCancel={onClose} disabledReason={ok ? undefined : t('root.range')}
      onSubmit={() => open.run({ minutes, reason: reason.trim() || undefined, ...(l.fixed ? {} : { record }) })}>
      {l.production && <p className="flex items-center gap-2 text-warning"><ShieldAlert size={16} aria-hidden />{t('root.production')}</p>}
      <Field label={t('root.minutes')} required hint={t('root.range')} error={ok ? undefined : t('root.range')}><NumberInput value={minutes} onChange={setMinutes} min={5} max={120} unit={t('root.unit')} autoFocus /></Field>
      <Field label={t('root.reason')} required={l.reasonNeeded} hint={t('root.reasonHint')}><TextInput value={reason} onChange={setReason} maxLength={500} /></Field>
      {l.fixed ? <p>{t(l.record ? 'root.always' : 'root.never')}</p> : <Switch checked={record} onChange={setRecord} label={t('root.record')} hint={t('root.recordHint')} />}
      {l.until && <p className="text-soft">{t('root.borrowed', { time: format.time(l.until) })}</p>}
    </Form>
  );
}

/** The seconds until a time, every second. */
function useLeft(until: string): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const x = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(x);
  }, []);
  return Math.max(0, Math.ceil((Date.parse(until) - now) / 1000));
}

/** The line above an elevated shell. It says by words and not only by colour that this is root, and how long. */
export function RootBar({ info, onInfo }: { info: ShellInfo; onInfo: (i: ShellInfo) => void }) {
  const t = useT('trm');
  const r = info.raised!;
  const left = useLeft(r.until);
  const over = !!r.over || left === 0;
  const [asking, setAsking] = useState(false);
  const [minutes, setMinutes] = useState<number | null>(15);
  const extend = useAction<{ id: string; minutes: number }, ShellInfo>('terminal.elevate.extend', {
    faults: 'inline', onDone: (i) => { onInfo(i); setAsking(false); }, done: () => t('root.extended'),
    ask: (i) => ({ title: t('root.extendTitle'), body: t('root.askBody', { count: i.minutes }), verb: t('root.extend'), keep: t('root.keep') }),
  });
  const warned = useRef('');
  useEffect(() => {
    if (over || left > 120 || warned.current === r.until) return;
    warned.current = r.until;
    notify({ tone: 'warning', text: t('root.soon'), body: t('root.soonNext'), key: 'trm-root' });
  }, [left, over, r.until, t]);
  const time = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 bg-danger px-2 py-1 text-small text-on-danger">
      <span className="flex items-center gap-1 font-semibold"><ShieldAlert size={14} aria-hidden />{t('root.frame')}</span>
      {r.recorded && <span className="flex items-center gap-1"><Circle size={10} fill="currentColor" aria-hidden />{t('root.recorded')}</span>}
      <span className="min-w-0 flex-1" role={over ? 'status' : undefined}>{over ? t('root.over') : <span className="tabular-nums">{t('root.left', { time })}</span>}</span>
      <Popover label={t('root.extendTitle')} open={asking} onOpenChange={setAsking} align="end" width="16rem" trigger={<Button small>{t('root.extend')}</Button>}>
        <Form submit={t('root.extend')} busy={extend.busy} fault={extend.fault} disabledReason={minutes !== null && minutes >= 5 && minutes <= 120 ? undefined : t('root.range')} onSubmit={() => extend.run({ id: info.id, minutes: minutes! })}>
          <Field label={t('root.more')} required hint={t('root.range')}><NumberInput value={minutes} onChange={setMinutes} min={5} max={120} unit={t('root.unit')} /></Field>
        </Form>
      </Popover>
    </div>
  );
}

interface Tape { id: string; person: string; account: string; reason: string; startedAt: string; endedAt?: string; size: number; cut: boolean }
/** What was written in elevated shells. Only text comes out, so a recording cannot act on the screen of its reader. */
export function Recordings({ onClose }: { onClose: () => void }) {
  const t = useT('trm');
  const list = useWish<Tape[]>('terminal.recordings');
  const [show, setShow] = useState<Tape | null>(null);
  const columns: Column<Tape>[] = [
    { id: 'person', header: t('tape.person'), value: (r) => r.person },
    { id: 'reason', header: t('root.reason'), value: (r) => r.reason || t('tape.noReason') },
    { id: 'began', header: t('list.started'), value: (r) => r.startedAt, cell: (r) => <Time at={r.startedAt} as="dateTime" />, width: 170 },
    { id: 'size', header: t('list.size'), value: (r) => r.size, cell: (r) => <Bytes value={r.size} />, align: 'end', width: 90, hideBelow: 560 },
  ];
  return (
    <>
      <Dialog open={!show} onClose={onClose} size="large" title={t('tape.title')} description={t('tape.about')}>
        <div className="h-[50dvh]">
          <View state={list} isEmpty={(l) => !l.length} empty={{ title: t('tape.none'), body: t('tape.noneBody') }}>
            {(l) => <Table label={t('tape.title')} rows={l} rowKey={(r) => r.id} columns={columns} fileName={false} onOpen={setShow}
              menu={([r]) => [{ label: t('tape.show'), icon: Eye, run: () => setShow(r!) }, { label: t('tape.load'), icon: Download, run: () => download('terminal.recording', { id: r!.id }) }]} />}
          </View>
        </div>
      </Dialog>
      {show && <Play tape={show} onClose={() => setShow(null)} />}
    </>
  );
}

const SHOWN = 1 << 20;
function Play({ tape, onClose }: { tape: Tape; onClose: () => void }) {
  const t = useT('trm');
  const [text, setText] = useState<string>();
  const [more, setMore] = useState(false);
  const [fault, setFault] = useState<Fault | null>(null);
  const [turn, setTurn] = useState(0);
  useEffect(() => {
    let dec = new TextDecoder();
    let all = '';
    setFault(null);
    const c = openChannel('terminal.recording', () => { dec = new TextDecoder(); all = ''; return { id: tape.id }; }, {
      onBytes(b) {
        if (all.length >= SHOWN) return;
        all += dec.decode(b, { stream: true });
        if (all.length >= SHOWN) {
          setMore(true);
          setText(all.slice(0, SHOWN));
          c.close();
        }
      },
      onEnd(f) {
        if (f) setFault(toFault(f));
        else setText(all);
      },
    });
    return () => c.close();
  }, [tape.id, turn]);
  return (
    <Dialog open onClose={onClose} size="large" title={t('tape.of', { name: tape.person })} description={tape.reason || t('tape.noReason')}
      footer={<><Button icon={Download} onClick={() => download('terminal.recording', { id: tape.id })}>{t('tape.load')}</Button><Button variant="primary" onClick={onClose}>{t('end.close')}</Button></>}>
      <DialogView state={{ data: text, fault, loading: text === undefined && !fault, retry: () => setTurn((n) => n + 1) }}>
        {(s) => (
          <div className="flex flex-col gap-2">
            {tape.cut && <p className="text-warning">{t('tape.cut')}</p>}
            {more && <p>{t('tape.more')}</p>}
            <CodeBlock label={t('tape.of', { name: tape.person })} text={s || t('tape.empty')} wrap maxHeight="55dvh" />
          </div>
        )}
      </DialogView>
    </Dialog>
  );
}
