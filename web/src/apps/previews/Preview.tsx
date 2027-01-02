import { Ellipsis, RotateCw, Share2, SquareArrowOutUpRight } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { isCancelled, toFault, useCan, useWindow, wish, type Fault } from '@/sdk';
import { Button, Empty, FaultNotice, IconButton, Menu, Notice, Progress, Segmented, TextInput, Toolbar } from '@/ui';
import { LIMITS, NoAnswer } from './border.ts';
import { keepPlace, TunnelHint, useOpen } from './parts.tsx';
import { Share } from './Share.tsx';
import type { Open } from './types.ts';

type Width = 'full' | 'tablet' | 'phone';
const widths = { full: '100%', tablet: '820px', phone: '390px' };
/** Pages of the gate after which only a new address helps. */
const over = ['closed', 'used', 'refused', 'host'] as const;

/** A running page of the server, private, with its own origin (PRV-02). */
export function Preview({ port, gate }: { port: number; gate: number }) {
  const t = useT('prv');
  const { params, setParams, setTitle, phone } = useWindow();
  const { open, inTab } = useOpen();
  const mayShare = useCan('previews.share');
  const [share, setShare] = useState(false);
  const path = String(params.path ?? '/');
  const name = params.name === 'outside' ? 'outside' as const : 'local' as const;
  const [typed, setTyped] = useState(path);
  const [width, setWidth] = useState<Width>('full');
  const [now, setNow] = useState<Open>();
  const [state, setState] = useState<'opening' | 'open' | 'silent' | 'no'>('opening');
  const [fault, setFault] = useState<Fault>();
  const [said, setSaid] = useState<string>();
  const [turn, setTurn] = useState(0);
  const frame = useRef<HTMLIFrameElement>(null);
  const opener = useRef(open);
  opener.current = open;
  const again = useCallback(() => setTurn((n) => n + 1), []);
  useEffect(() => {
    setTitle(t('titleOf', { port: String(port) }));
    return () => setTitle('');
  }, [port, setTitle, t]);
  useEffect(() => setTyped(path), [path]);

  useEffect(() => {
    let gone = false;
    let mine: Open | undefined;
    let late: ReturnType<typeof setTimeout> | undefined;
    setState('opening');
    setFault(undefined);
    setSaid(undefined);
    setNow(undefined);
    const close = (o: Open) => void wish('previews.close', { id: o.id }).catch(() => {}); // it also ends with the session
    void (async () => {
      try {
        const o = await opener.current({ port, path, name });
        if (!o) return void (gone || setState('no'));
        if (gone) return close(o);
        mine = o;
        setNow(o);
        setState('open');
        // The browser does not tell whether the page came. The gate does: it reports every address that was used.
        let tries = 0;
        const look = async () => {
          const l = await wish<Open[]>('previews.list', {}).catch(() => undefined);
          if (gone || l?.some((x) => x.id === o.id)) return;
          if (++tries >= 4) setState('silent');
          else late = setTimeout(() => void look(), 1500);
        };
        late = setTimeout(() => void look(), 1000);
      } catch (e) {
        if (gone || isCancelled(e)) return;
        if (e instanceof NoAnswer) setState('silent');
        else { setFault(toFault(e)); setState('no'); }
      }
    })();
    return () => { gone = true; clearTimeout(late); if (mine) close(mine); };
  }, [port, path, name, turn]);

  useEffect(() => {
    if (!now) return;
    const hear = (e: MessageEvent) => {
      const kind = (e.data as { novaPreview?: unknown } | null)?.novaPreview;
      if (e.origin === now.origin && e.source === frame.current?.contentWindow && typeof kind === 'string') setSaid(kind);
    };
    window.addEventListener('message', hear);
    return () => window.removeEventListener('message', hear);
  }, [now]);

  const go = () => {
    const p = typed.startsWith('/') ? typed : `/${typed}`;
    if (p === path) again();
    else setParams({ path: p === '/' ? undefined : p });
  };
  const tab = () => { keepPlace('tab'); void inTab({ port, path, name }); };
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Toolbar label={t('titleOf', { port: String(port) })}>
        <IconButton icon={RotateCw} label={t('reload')} onClick={again} />
        <span className="font-mono text-soft">{`:${port}`}</span>
        <div className="min-w-24 flex-1"><TextInput label={t('address')} mono value={typed} onChange={setTyped} onEnter={go} /></div>
        {!phone && <Segmented label={t('width.label')} value={width} onChange={setWidth} options={(['full', 'tablet', 'phone'] as const).map((w) => ({ value: w, label: t(`width.${w}`) }))} />}
        <Menu trigger={<IconButton icon={Ellipsis} label={t('more')} />} items={[
          { label: t('openTab'), icon: SquareArrowOutUpRight, run: tab },
          { label: t('share.verb'), icon: Share2, disabledReason: mayShare ? undefined : t('share.right'), run: () => setShare(true) },
          'divider',
          { label: t('name.local'), checked: name === 'local', run: () => setParams({ name: undefined }) },
          { label: t('name.outside'), checked: name === 'outside', run: () => setParams({ name: 'outside' }) },
          'divider',
          { label: t('who'), run: () => setParams({ conflict: port }) },
        ]} />
      </Toolbar>
      {share && <Share port={port} path={path} name={name} onClose={() => setShare(false)} />}
      {said === 'blocked' && <div className="p-(--pad)"><Notice tone="warning" title={t('said.blocked')} action={{ label: t('openTab'), run: tab }}>{t('said.blockedBody')}</Notice></div>}
      {over.includes(said as 'closed') && <div className="p-(--pad)"><Notice title={t('said.over')} action={{ label: t('again'), run: again }} /></div>}
      {state === 'silent' && <div className="p-(--pad)"><TunnelHint gate={gate} retry={again} /></div>}
      <div className="min-h-0 flex-1 overflow-auto bg-sunken">
        {state === 'opening' ? <div className="p-(--pad)"><Progress label={t('opening')} /></div>
          : fault ? <div className="flex flex-col items-start gap-4 p-(--pad)"><FaultNotice fault={fault} /><Button onClick={again}>{t('again')}</Button></div>
            : now ? (
              <iframe key={now.id} ref={frame} src={now.address} title={t('titleOf', { port: String(port) })} sandbox={LIMITS} referrerPolicy="no-referrer" allow="fullscreen 'none'"
                className="mx-auto block h-full border-0" style={{ width: widths[phone ? 'full' : width], background: 'white' }} />
            ) : <Empty title={t('notOpen')} action={{ label: t('again'), run: again }} />}
      </div>
    </div>
  );
}
