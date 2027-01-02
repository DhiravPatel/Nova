import { History, MonitorSmartphone } from 'lucide-react';
import { useState } from 'react';
import { askForAccess } from '@/sdk/access.ts';
import { notifyFault, useAction } from '@/sdk/action.ts';
import { useWish } from '@/sdk/cache.ts';
import { format } from '@/sdk/format.ts';
import { can, useMe } from '@/sdk/me.ts';
import { notify } from '@/sdk/notices.ts';
import { refreshMe } from '@/sdk/session.ts';
import { useStore } from '@/sdk/store.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Dialog, DialogView, Notice, Time } from '@/ui';
import { keepBoth, place, takeOver } from './continue.ts';
import { openWindow } from './desk.ts';
import { linkProblem } from './links.ts';
import { damaged, earlierOpen, restoreEarlier } from './persist.ts';
import { appTitle } from './registry.ts';
import { useShell } from './texts.ts';

function useTake() {
  const [busy, setBusy] = useState(false);
  return { busy, run: () => { setBusy(true); void takeOver().catch(notifyFault).finally(() => setBusy(false)); } };
}

/** Another device is active: take over, or keep two desktops (DSK-06). Asked once, when this page opens. */
export function ContinueDialog() {
  const t = useShell();
  const p = useStore(place);
  const take = useTake();
  return (
    <Dialog open={p.state === 'ask'} onClose={keepBoth} title={t('continue.title')} description={t('continue.body', { device: p.device, time: p.since ? format.time(p.since) : '–' })} footer={
      <><Button onClick={keepBoth}>{t('continue.both')}</Button><Button variant="primary" autoFocus busy={take.busy} onClick={take.run}>{t('continue.here')}</Button></>
    }>
      <p className="text-soft">{t('continue.bothHint')}</p>
    </Dialog>
  );
}

/** Stands on the page that was left, until somebody goes on here. */
export function LeftBanner() {
  const t = useShell();
  const p = useStore(place);
  const take = useTake();
  if (p.state !== 'left' && p.state !== 'both') return null;
  return (
    <div role="status" className="drop relative z-(--z-bar) flex shrink-0 flex-wrap items-center gap-x-3 gap-y-1 border-b border-line bg-raised px-3 py-1.5">
      <MonitorSmartphone size={17} aria-hidden className="text-info" />
      <p className="min-w-0 flex-1">{p.state === 'left' ? t('continue.left', { device: p.device || t('continue.otherDevice') }) : t('continue.own')}</p>
      <Button small busy={take.busy} onClick={take.run}>{p.state === 'left' ? t('continue.back') : t('continue.join')}</Button>
    </div>
  );
}

interface Earlier { id: number; at: string; windows: number; spaces: number }
/** The last five layouts: by themselves when the stored one cannot be read (DSK-06-E2), and on demand. */
export function EarlierDialog() {
  const c = useCore();
  const t = useShell();
  const broken = useStore(damaged);
  const asked = useStore(earlierOpen);
  const open = broken || asked;
  const close = () => { damaged.set(false); earlierOpen.set(false); };
  return (
    <Dialog open={open} onClose={close} title={broken ? t('earlier.broken') : t('earlier.title')} description={broken ? t('earlier.brokenNext') : t('earlier.about')} footer={<Button onClick={close}>{broken ? t('earlier.clean') : c('close')}</Button>}>
      {open && <EarlierList onDone={close} />}
    </Dialog>
  );
}
function EarlierList({ onDone }: { onDone: () => void }) {
  const t = useShell();
  const state = useWish<{ layouts: Earlier[] }>('desktop.layouts', {});
  const use = (e: Earlier) => restoreEarlier(e.id).then((ok) => {
    if (ok) notify({ tone: 'success', text: t('earlier.done') });
    else notify({ tone: 'warning', text: t('earlier.unreadable') });
    if (ok) onDone();
  }, notifyFault);
  return (
    <DialogView state={state} isEmpty={(d) => !d.layouts.length} empty={{ icon: History, title: t('earlier.none'), body: t('earlier.noneBody') }}>
      {(d) => (
        <ul className="divide-y divide-line">
          {d.layouts.map((e) => (
            <li key={e.id} className="flex items-center gap-3 py-2">
              <div className="min-w-0 flex-1"><Time at={e.at} /><p className="text-small text-soft">{t('earlier.has', { windows: e.windows, spaces: e.spaces })}</p></div>
              <Button small onClick={() => void use(e)}>{t('earlier.use')}<span className="sr-only"> {format.dateTime(e.at)}</span></Button>
            </li>
          ))}
        </ul>
      )}
    </DialogView>
  );
}

/** Why a link leads nowhere here, and what helps (DSK-16). */
export function LinkDialog() {
  const c = useCore();
  const t = useShell();
  const p = useStore(linkProblem);
  const me = useMe();
  const on = useAction<{ states: Record<string, string> }>('settings.modules.set', {
    done: () => t('modules.isOn'),
    onDone: () => { const { appId, params } = p!; linkProblem.set(null); void refreshMe().then(() => openWindow(appId, params)); },
  });
  if (!p) return null;
  const close = () => linkProblem.set(null);
  const app = p.app ? appTitle(p.app) : p.appId;
  const permission = [p.app?.permission ?? []].flat()[0];
  const may = can('server.modules');
  return (
    <Dialog open onClose={close} title={t(`link.${p.why}.title`, { app })} description={t(`link.${p.why}.body`, { app, server: p.server || t('link.otherServer'), here: me.server.name, may: may ? 'yes' : 'no' })} footer={
      <>
        <Button onClick={close}>{c('close')}</Button>
        {p.why === 'right' && permission && <Button variant="primary" autoFocus onClick={() => { close(); askForAccess({ permission }); }}>{c('access.ask')}</Button>}
        {p.why === 'off' && may && <Button variant="primary" autoFocus busy={on.busy} onClick={() => void on.run({ states: { [p.app!.module]: 'on' } })}>{t('link.off.do')}</Button>}
      </>
    }>
      {p.why === 'server' && <Notice tone="info">{t('link.server.next', { server: p.server || t('link.otherServer') })}</Notice>}
    </Dialog>
  );
}
