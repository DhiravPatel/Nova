import { createElement, lazy, Suspense, useCallback, useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { can, useMe, useStream, useWindow } from '@/sdk';
import { Skeleton, streamState, Tabs } from '@/ui';
import { ActProvider } from './Act.tsx';
import { Change } from './Change.tsx';
import { Create } from './Create.tsx';
import { Detail } from './Detail.tsx';
import { Engines } from './Engines.tsx';
import { Guard } from './Guard.tsx';
import { Install } from './Install.tsx';
import { Overview } from './Overview.tsx';
import { Removed } from './Removed.tsx';
import { sections } from './sections.ts';
import { ref, type EngineState, type Live, type Need, type Ref, type Row } from './types.ts';

export interface Picture { engines: EngineState[]; rows: Row[]; use: Record<string, Need> }

// Made once: a new component for each drawing would begin anew each time.
const bodies = new Map(sections.flatMap((s) => (s.component ? [[s.id, createElement(lazy(() => s.component!.load()))] as const] : [])));

export default function App() {
  const t = useT('ctr');
  const { params, setParams } = useWindow();
  const [picture, setPicture] = useState<Picture>();
  const rows = useRef(new Map<string, Row>());
  // One subscription for this window; the server keeps one connection to the engine for everybody.
  const live = useStream<Live>('containers.live', {}, (m) => {
    if (m.first) rows.current.clear();
    for (const id of m.gone ?? []) rows.current.delete(id);
    for (const r of m.rows) rows.current.set(r.id, r);
    const list = m.first || m.gone || m.rows.length ? [...rows.current.values()] : undefined;
    setPicture((p) => ({ engines: m.engines ?? (m.first ? [] : (p?.engines ?? [])), rows: list ?? p?.rows ?? [], use: m.use ?? p?.use ?? {} }));
  });
  const state = useMemo(() => streamState(live, picture), [live, picture]);
  const back = useCallback(() => setParams({ view: undefined, container: undefined, tab: undefined, again: undefined, image: undefined }), [setParams]);
  const id = String(params.container ?? '');
  // While it is changed, a container can go before the job has told who took its place.
  const seen = useRef<Ref>(undefined);
  const now = picture?.rows.find((r) => r.id === id);
  if (now) seen.current = ref(now);
  const known = seen.current?.id === id ? seen.current : undefined;
  useMe(); // rights can change while the window is open
  const shown = sections.filter((s) => !s.permission || can(s.permission));
  const section = shown.find((s) => s.id === params.section) ?? shown[0];
  const body = bodies.get(section?.id ?? '');
  const page = body ? <Suspense fallback={<Skeleton />}>{body}</Suspense> : <Overview state={state} label={t('app.title')} />;
  return (
    <ActProvider rows={picture?.rows ?? []}>
      {params.view === 'engines' ? <Engines back={back} />
        : params.view === 'guard' ? <Guard back={back} />
          : params.view === 'install' ? <Install back={() => setParams({ view: 'engines' })} />
            : params.view === 'removed' ? <Removed back={back} />
              : params.view === 'create' ? (picture ? <Create engines={picture.engines} rows={picture.rows} back={back} /> : <Skeleton />)
                : params.view === 'change' && id && known ? <Change key={id} which={known} back={() => setParams({ view: undefined })} />
          : id ? <Detail key={id} id={id} state={state} back={back} />
            : shown.length > 1 ? (
              // Another section begins at its own start: what was chosen in the last one is left behind.
              <Tabs label={t('section.label')} value={section!.id} tabs={shown.map((s) => ({ id: s.id, label: t(s.title), icon: s.icon }))}
                onChange={(v) => setParams({ ...Object.fromEntries(Object.keys(params).map((k) => [k, undefined])), section: v === 'containers' ? undefined : v })}>{page}</Tabs>
            ) : page}
    </ActProvider>
  );
}
