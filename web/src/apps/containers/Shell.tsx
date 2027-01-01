import { Suspense, useState } from 'react';
import { useT } from '@/i18n';
import { useAction, useCan, useWindow, useWish } from '@/sdk';
import { standardPrefs, TerminalScreen, type ShellInfo, type TerminalChoices } from '@/shared/terminal';
import { Button, Choice, Form, Notice } from '@/ui';
import { Reason } from './Act.tsx';
import { ref, type Ref, type Row } from './types.ts';

interface Input extends Ref { user: 'own' | 'root'; helper?: boolean; reason?: string }

/** A shell inside of one container. It ends with its window; what it changes ends with the container. */
export function Shell({ row, live }: { row: Row; live: boolean }) {
  const t = useT('ctr');
  const { setParams, visible, active, phone } = useWindow();
  const helper = useCan('engine.manage');
  const terminal = useCan('terminal.use');
  const choices = useWish<TerminalChoices>('terminal.choices', {}, { enabled: terminal, keep: true });
  const [user, setUser] = useState<'own' | 'root'>('own');
  const [reason, setReason] = useState('');
  const [needsReason, setNeedsReason] = useState(false);
  const [beside, setBeside] = useState(false);
  const [door, setDoor] = useState<{ id: string; helper: boolean }>();
  const [info, setInfo] = useState<ShellInfo>();
  const open = useAction<Input, { door: string }>('containers.shell.open', { faults: 'inline', ask: () => ({ title: t('shell.askTitle', { name: row.name }), body: t('shell.askBody'), verb: t('shell.askVerb', { name: row.name }), keep: t('guard.leave') }) });
  const start = async (with_ = beside) => {
    const out = await open.run({ ...ref(row), user, ...(with_ && { helper: true }), ...(reason.trim() && { reason: reason.trim() }) });
    if (out) { setInfo(undefined); setDoor({ id: out.door, helper: with_ }); }
  };
  if (open.fault?.code === 'CTR-SHELL-REASON' && !needsReason) setNeedsReason(true);
  const ended = info?.state === 'ended';
  // No shell inside: the program ended before anybody could type (CTR-08-E1).
  const none = info?.reason === 'start' || open.fault?.code === 'CTR-08-E1';
  const note = <Notice tone="warning" title={t('shell.lost')}>{t('shell.lostBody')}</Notice>;
  if (door) {
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="shrink-0 p-2">{note}</div>
        {ended && info.reason === 'container' && <div className="shrink-0 p-2"><Notice tone="danger" title={t('shell.stopped')} action={{ label: t('job.log'), run: () => setParams({ tab: 'logs', from: 'start' }) }} /></div>}
        {none && !door.helper && helper && <div className="shrink-0 p-2"><Notice title={t('shell.none')} action={{ label: t('shell.helper'), run: () => { setBeside(true); setDoor(undefined); } }}>{t('shell.helperHint')}</Notice></div>}
        <div className="min-h-0 flex-1">
          <Suspense fallback={null}>
            <TerminalScreen key={door.id} id={door.id} stream="containers.shell" label={t('shell.label', { name: row.name })} active={active} visible={visible} prefs={choices.data?.prefs ?? standardPrefs} keyBar={phone}
              onInfo={setInfo} onNew={() => setDoor(undefined)} onClose={() => setDoor(undefined)} />
          </Suspense>
        </div>
      </div>
    );
  }
  return (
    <div className="max-w-3xl p-(--pad)">
      <div className="mb-4">{note}</div>
      <Form submit={t(beside ? 'shell.openHelper' : 'shell.open')} busy={open.busy} fault={needsReason && open.fault?.code === 'CTR-SHELL-REASON' ? null : open.fault} disabledReason={live && row.status === 'running' ? undefined : t('shell.off')} onSubmit={() => void start()}>
        {!beside && <Choice label={t('user')} value={user} onChange={setUser} options={[{ value: 'own', label: t('shell.own'), hint: t('shell.ownHint') }, { value: 'root', label: t('rootUser'), hint: t('shell.rootHint') }]} />}
        {needsReason && open.fault && <Notice title={open.fault.message}>{open.fault.next}</Notice>}
        {(needsReason || beside) && <Reason value={reason} onChange={setReason} />}
        {beside && <Notice title={t('shell.helperTitle')}>{t('shell.helperBody')}</Notice>}
        {helper && <div><Button small variant="quiet" onClick={() => { setBeside(!beside); open.clear(); }}>{t(beside ? 'shell.inside' : 'shell.noShell')}</Button></div>}
      </Form>
    </div>
  );
}
