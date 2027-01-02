import { Stethoscope } from 'lucide-react';
import { Suspense } from 'react';
import { useT } from '@/i18n';
import { can, listApps, openApp } from '@/sdk';
import { Button } from '@/ui';

interface Reach { target?: string; port?: number | null; small?: boolean }

/**
 * Leads from a connection that fails to the test that takes it apart (NET-02), with the target filled in.
 * Shows nothing to people who may not test, or while there is no target. Never hand over an address with a password in it.
 */
export function TestConnection({ target, port, small = true }: Reach) {
  const at = target?.trim();
  if (!at || !can('network.diagnose') || !listApps().some((a) => a.id === 'network')) return null;
  // The texts of Network are loaded only now; nothing else of the page waits for them.
  return <Suspense fallback={null}><Lead target={at} port={port} small={small} /></Suspense>;
}

function Lead({ target, port, small }: Reach) {
  const t = useT('net');
  // A window of its own: an open test may still be running, and keeps its target.
  return <Button small={small} icon={Stethoscope} onClick={() => openApp('network', { tab: 'test', target, ...(port && { port }) }, { newWindow: true })}>{t('test.lead')}</Button>;
}
