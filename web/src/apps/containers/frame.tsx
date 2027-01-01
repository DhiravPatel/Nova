import type { ReactNode } from 'react';
import { useT } from '@/i18n';
import { useCan, useWindow, useWish } from '@/sdk';
import { Combobox, Empty, Field, Segmented } from '@/ui';
import type { Live } from './types.ts';

/** Messages above a list that fills the rest of the page. */
export const Body = ({ head, children }: { head?: ReactNode; children: ReactNode }) => (
  <div className="flex h-full min-h-0 flex-col"><div className="max-h-1/2 shrink-0 overflow-y-auto">{head}</div><div className="min-h-0 flex-1">{children}</div></div>
);

/** A page of its own height that scrolls as a whole. */
export const Scroll = ({ children }: { children: ReactNode }) => <div className="h-full overflow-y-auto">{children}</div>;

/** The connected engines, and the one that the page shows. Its name stays in the address. */
export function useEngine() {
  const { params, setParams } = useWindow();
  const look = useWish<Live>('containers.list', {}, { on: ['engine.*'] });
  const engines = (look.data?.engines ?? []).filter((e) => e.use === 'full' || e.use === 'view');
  const engine = engines.find((e) => e.kind === params.on) ?? engines[0];
  return { look, engines, rows: look.data?.rows ?? [], engine, full: engine?.use === 'full', choose: (kind: string) => setParams({ on: kind }) };
}

/** Only shown when there is a choice. */
export function EngineChoice({ of }: { of: ReturnType<typeof useEngine> }) {
  const t = useT('ctr');
  return of.engines.length > 1 ? <Segmented label={t('create.engine')} value={of.engine!.kind} onChange={of.choose} options={of.engines.map((e) => ({ value: e.kind, label: e.name }))} /> : null;
}

/** What a page says while no engine is connected. */
export function NoEngine() {
  const t = useT('ctr');
  const { setParams } = useWindow();
  const may = useCan('engine.manage');
  return <Empty title={t('none.engine')} body={t(may ? 'none.engineBody' : 'none.engineAsk')} action={may ? { label: t('engine.connect'), run: () => setParams({ view: 'engines' }) } : undefined} />;
}

/** The choice of a project; nothing if there is none to choose. */
export function ProjectField({ value, onChange, hint }: { value: string; onChange: (v: string) => void; hint: string }) {
  const t = useT('ctr');
  const may = useCan('projects.read');
  const list = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: may }).data?.projects ?? [];
  return list.length ? <Field label={t('project')} hint={hint}><Combobox strict value={value} onChange={onChange} options={[{ value: '', label: t('create.noProject') }, ...list.map((p) => ({ value: p.id, label: p.name }))]} /></Field> : null;
}

/** The project by its name. */
export function useProjectNames() {
  const may = useCan('projects.read');
  const list = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: may }).data?.projects ?? [];
  return (id?: string) => list.find((p) => p.id === id)?.name ?? '';
}
