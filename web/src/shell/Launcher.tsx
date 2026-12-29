import { useState } from 'react';
import type { AppDef } from '@/sdk/apps.ts';
import { me } from '@/sdk/me.ts';
import { useStore } from '@/sdk/store.ts';
import { cx, useCore } from '@/ui/base.ts';
import { Dialog, Empty, SearchInput } from '@/ui';
import { desk, openWindow } from './desk.ts';
import { launcherOpen, searchOpen } from './panels.ts';
import { allowedApps, appTitle } from './registry.ts';
import { prepareApp } from './Window.tsx';

const groups = ['work', 'run', 'watch', 'manage'] as const;

export function Launcher() {
  const c = useCore();
  const open = useStore(launcherOpen);
  return <Dialog open={open} onClose={() => launcherOpen.set(false)} title={c('launcher.title')} size="large">{open && <Apps />}</Dialog>;
}

function Apps() {
  const c = useCore();
  useStore(me);
  const used = useStore(desk, (d) => d.used);
  const [text, setText] = useState('');
  const all = allowedApps();
  const hits = all.filter((a) => appTitle(a).toLowerCase().includes(text.trim().toLowerCase()));
  const often = all.filter((a) => (used[a.id] ?? 0) > 1).sort((a, b) => used[b.id]! - used[a.id]!).slice(0, 5);
  const start = (a: AppDef, newWindow: boolean) => {
    launcherOpen.set(false);
    openWindow(a.id, undefined, { newWindow });
  };
  if (!all.length) return <Empty title={c('launcher.noApps')} body={c('launcher.noAppsBody')} />;
  const grid = (l: AppDef[]) => (
    <ul className="grid grid-cols-[repeat(auto-fill,minmax(6.5rem,1fr))] gap-1">
      {l.map((a) => (
        <li key={a.id}>
          <button type="button" onClick={(e) => start(a, e.ctrlKey || e.metaKey)} onPointerEnter={() => prepareApp(a)} className="flex h-24 w-full flex-col items-center justify-center gap-2 rounded-md p-1 text-center hover:bg-hover">
            <span className="flex size-11 items-center justify-center rounded-lg border border-line bg-panel text-accent"><a.icon size={22} aria-hidden strokeWidth={1.5} /></span>
            <span className="line-clamp-2 leading-tight">{appTitle(a)}</span>
          </button>
        </li>
      ))}
    </ul>
  );
  return (
    <>
      <div className="mb-4"><SearchInput label={c('launcher.search')} value={text} onChange={setText} delayMs={0} autoFocus /></div>
      {text.trim() ? (hits.length ? grid(hits) : <Empty title={c('launcher.none')} body={c('launcher.noneBody')} action={{ label: c('launcher.openSearch'), run: () => { launcherOpen.set(false); searchOpen.set('all'); } }} />) : (
        <>
          <Group title={c('launcher.recent')}>{often.length ? grid(often) : <p className="text-soft">{c('launcher.recentEmpty')}</p>}</Group>
          {groups.map((g) => {
            const l = all.filter((a) => a.group === g);
            return l.length > 0 && <Group key={g} title={c(`launcher.groups.${g}`)}>{grid(l)}</Group>;
          })}
        </>
      )}
    </>
  );
}
const Group = ({ title, children }: { title: string; children: React.ReactNode }) => <section className={cx('mb-5')}><h3 className="mb-1 text-small font-semibold text-soft">{title}</h3>{children}</section>;
