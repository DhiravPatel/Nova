import { useEffect, useState, type ReactNode } from 'react';
import { tr } from '@/i18n';
import type { Hello } from '@/sdk/live.ts';
import type { Fault } from '@/sdk/fault.ts';
import { FaultNotice, Notice } from '@/ui';
import { useGate } from './texts.ts';

/** The page around everything before the desktop. */
export function Frame({ title, tab = title, hello, children, wide, bare }: { title: string; /** For the tab of the browser. */ tab?: string; hello: Hello; children: ReactNode; wide?: boolean; /** Not even the name of the server. */ bare?: boolean }) {
  const t = useGate();
  useEffect(() => {
    document.title = tab;
  }, [tab]);
  return (
    <main className="h-full overflow-y-auto bg-ground">
      <div className="flex min-h-full items-center justify-center p-4">
        <div className={`${wide ? 'w-xl' : 'w-md'} max-w-full rounded-lg bg-panel p-6 shadow-window`}>
          <h1 className="text-title font-semibold [overflow-wrap:anywhere]">{title}</h1>
          <p className="mb-4 text-small text-soft [overflow-wrap:anywhere]">{!bare && <>{hello.serverName} · </>}{t(hello.mode === 'public' ? 'public' : 'tunnel')}</p>
          <div className="flex flex-col gap-4">
            {hello.diskFull && <Notice tone="warning" title={tr('core', 'full.title')}>{tr('core', 'full.door')}</Notice>}
            {children}
          </div>
        </div>
      </div>
    </main>
  );
}

/** A refusal, and how long the pause still lasts. */
export function Refusal({ fault }: { fault: Fault | null }) {
  const t = useGate();
  const ms = Number(fault?.data?.['retryAfterMs'] ?? 0);
  const [left, setLeft] = useState(0);
  useEffect(() => {
    const until = Date.now() + ms;
    const tick = () => setLeft(Math.max(0, Math.ceil((until - Date.now()) / 1000)));
    tick();
    if (!ms) return;
    const timer = setInterval(tick, 500);
    return () => clearInterval(timer);
  }, [fault, ms]);
  if (!fault) return null;
  return (
    <>
      <FaultNotice fault={fault} />
      {left > 0 && <Notice tone="neutral">{left > 120 ? t('waitMinutes', { minutes: Math.ceil(left / 60) }) : t('wait', { seconds: left })}</Notice>}
    </>
  );
}

/** A passkey page needs a name; "localhost" leads to the same tunnel. */
export function localAddress(hash = ''): string | null {
  const bare = location.hostname === '[::1]' || /^127(\.\d+){3}$/.test(location.hostname);
  return bare ? `${location.protocol}//localhost${location.port ? `:${location.port}` : ''}/${hash}` : null;
}

export function UseLocal({ hash }: { hash?: string }) {
  const t = useGate();
  const to = localAddress(hash);
  if (!to) return null;
  return <Notice action={{ label: t('useLocal', { address: new URL(to).host }), run: () => location.assign(to) }}>{t('useLocalBody')}</Notice>;
}
