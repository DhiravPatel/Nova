import { useCallback, useMemo, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { useStream, useWindow } from '@/sdk';
import { streamState } from '@/ui';
import { ActProvider } from './Act.tsx';
import { Detail } from './Detail.tsx';
import { Engines } from './Engines.tsx';
import { Guard } from './Guard.tsx';
import { Overview } from './Overview.tsx';
import type { EngineState, Live, Need, Row } from './types.ts';

export interface Picture { engines: EngineState[]; rows: Row[]; use: Record<string, Need> }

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
  const back = useCallback(() => setParams({ view: undefined, container: undefined, tab: undefined }), [setParams]);
  const id = String(params.container ?? '');
  return (
    <ActProvider rows={picture?.rows ?? []}>
      {params.view === 'engines' ? <Engines back={back} />
        : params.view === 'guard' ? <Guard back={back} />
          : id ? <Detail key={id} id={id} state={state} back={back} />
            : <Overview state={state} label={t('app.title')} />}
    </ActProvider>
  );
}
