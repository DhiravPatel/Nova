import { ExternalLink, PanelBottom, PanelRight, Plus, SquareTerminal, X } from 'lucide-react';
import { Suspense, useCallback, useEffect, useRef, useState, type Ref } from 'react';
import { useT } from '@/i18n';
import { openApp, toFault, useCan, wish, type Fault } from '@/sdk';
import { shellName, standardPrefs, TerminalScreen, useChoices, type ScreenHandle, type ShellInfo } from '@/shared/terminal';
import { Empty, FaultNotice, IconButton } from '@/ui';

interface Props {
  root: string;
  shell: string | null;
  place: 'below' | 'right';
  active: boolean;
  visible: boolean;
  phone: boolean;
  onShell: (id: string | undefined) => void;
  onPlace: (p: 'below' | 'right') => void;
  onHide: () => void;
  onPath: (path: string, line: number, col?: number) => void;
  ref?: Ref<ScreenHandle>;
}

/** A shell beside the code (EDT-10). It is the same shell as in the application Terminal and goes on without this window. */
export function TerminalPanel(p: Props) {
  const t = useT('edt');
  return useCan('terminal.use') ? <Shell {...p} /> : <Empty icon={SquareTerminal} title={t('term.denied')} body={t('term.deniedBody')} action={{ label: t('menu.hideTerminal'), run: p.onHide }} />;
}

function Shell({ root, shell, place, active, visible, phone, onShell, onPlace, onHide, onPath, ref }: Props) {
  const t = useT('edt');
  const choices = useChoices();
  const [info, setInfo] = useState<ShellInfo | null>(null);
  const [fault, setFault] = useState<Fault | null>(null);
  const [mine, setMine] = useState(true);
  const box = useRef<HTMLDivElement>(null);
  const opening = useRef(false);
  const open = useCallback(async (o: { folder?: string; plain?: boolean } = {}) => {
    if (opening.current) return;
    opening.current = true;
    setFault(null);
    try {
      onShell((await wish<ShellInfo>('terminal.open', { folder: root, ...o })).id);
      setMine(true);
    } catch (e) {
      setFault(toFault(e));
    } finally {
      opening.current = false;
    }
  }, [root, onShell]);
  useEffect(() => {
    if (!shell && !fault) void open();
  }, [shell, fault, open]);
  // The keyboard belongs either to the text or to the shell.
  useEffect(() => {
    const f = (e: FocusEvent) => setMine(!!box.current?.contains(e.target as Node));
    document.addEventListener('focusin', f);
    return () => document.removeEventListener('focusin', f);
  }, []);
  return (
    <section ref={box} aria-label={t('term.label')} className="flex h-full min-h-0 flex-col">
      <div className="flex h-8 shrink-0 items-center gap-1 border-b border-line bg-sunken px-2 text-small touch:h-10">
        <SquareTerminal size={14} aria-hidden className="text-soft" />
        <span className="min-w-0 flex-1 truncate">{info ? shellName(info, choices.data?.home) : t('term.label')}</span>
        <IconButton small icon={Plus} label={t('term.new')} onClick={() => void open()} />
        {!phone && <IconButton small icon={place === 'right' ? PanelBottom : PanelRight} label={place === 'right' ? t('term.below') : t('term.right')} onClick={() => onPlace(place === 'right' ? 'below' : 'right')} />}
        {shell && !phone && <IconButton small icon={ExternalLink} label={t('term.window')} onClick={() => { if (openApp('terminal', { shell }, { newWindow: true })) { onShell(undefined); onHide(); } }} />}
        <IconButton small icon={X} label={t('menu.hideTerminal')} onClick={onHide} />
      </div>
      <div className="min-h-0 flex-1">
        {fault ? <div className="p-2"><FaultNotice fault={fault} retry={() => open()} /></div>
          : shell && (
            <Suspense fallback={null}>
              <TerminalScreen key={shell} ref={ref} id={shell} label={t('term.label')} active={active && mine} visible={visible} prefs={choices.data?.prefs ?? standardPrefs} keyBar={phone} home={choices.data?.home}
                onInfo={setInfo} onNew={(o) => void open(o)} onClose={() => { onShell(undefined); onHide(); }} onPlace={onPath} />
            </Suspense>
          )}
      </div>
    </section>
  );
}
