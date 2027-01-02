import { Bookmark, SquareTerminal } from 'lucide-react';
import { useEffect, useState } from 'react';
import { openApp } from '@/sdk/apps.ts';
import { toFault, type Fault } from '@/sdk/fault.ts';
import { help, putAtPrompt } from '@/sdk/help.ts';
import { useCan } from '@/sdk/me.ts';
import { stable, useStore } from '@/sdk/store.ts';
import { wish } from '@/sdk/wish.ts';
import { useCore } from './base.ts';
import { Button, CopyButton } from './button.tsx';
import { Skeleton } from './states.tsx';

interface Line { words: { text: string; why?: string }[]; text: string; root?: boolean }
export interface CommandOut { action: string; title: string; lines: Line[]; says?: string; differs: string[]; blanks?: boolean }

/** Commands part by part, what NOVA does besides, and what can be done with them (HLP-01). */
export function CommandLines({ out, onLeave }: { out: CommandOut; onLeave?: () => void }) {
  const c = useCore();
  const snippets = useCan('runbooks.write');
  const terminal = useCan('terminal.use');
  const go = (open: () => unknown) => {
    onLeave?.();
    // The dialog gives the keyboard back first.
    setTimeout(open, 0);
  };
  const all = out.lines.map((l) => l.text).join('\n');
  return (
    <div className="flex flex-col gap-2">
      {out.says && <p className="font-semibold">{out.says}</p>}
      <ol className="flex flex-col gap-3">
        {out.lines.map((l, i) => (
          <li key={i}>
            <div className="flex items-start gap-1 rounded-md border border-line bg-sunken py-1 pr-1 pl-3">
              <code tabIndex={0} className="min-w-0 flex-1 py-1 font-mono text-small whitespace-pre-wrap [overflow-wrap:anywhere]">{l.text}</code>
              <CopyButton text={l.text} label={c('help.copyLine', { number: i + 1 })} />
            </div>
            <dl className="mt-1 grid grid-cols-[minmax(0,auto)_minmax(0,1fr)] gap-x-3 gap-y-0.5 text-small">
              {l.words.filter((w) => w.why).map((w, n) => <div key={n} className="contents"><dt className="max-w-48 font-mono [overflow-wrap:anywhere]">{w.text}</dt><dd className="text-soft">{w.why}</dd></div>)}
            </dl>
          </li>
        ))}
      </ol>
      {out.blanks && <p className="text-small text-soft">{c('help.blanks')}</p>}
      {out.differs.length > 0 && <div className="text-small"><p className="font-semibold">{c('help.differs')}</p><ul className="list-disc pl-5">{out.differs.map((d) => <li key={d}>{d}</li>)}</ul></div>}
      {(snippets || terminal) && (
        <div className="flex flex-wrap gap-2">
          {terminal && <Button small icon={SquareTerminal} onClick={() => go(() => putAtPrompt(all))}>{c('help.terminal')}</Button>}
          {snippets && <Button small icon={Bookmark} onClick={() => go(() => openApp('snippets', { command: all }))}>{c('help.snippet')}</Button>}
        </div>
      )}
    </div>
  );
}

function Ask({ action, input, name, onLeave }: { action: string; input?: unknown; name?: string; onLeave?: () => void }) {
  const c = useCore();
  const [s, setS] = useState<{ out?: CommandOut; fault?: Fault }>({});
  const key = stable({ action, input, name });
  // Not through the cache: the values can hold a secret, which the answer replaces but a cache would keep.
  useEffect(() => {
    const stop = new AbortController();
    wish<CommandOut>('hlp.command', JSON.parse(key), { reading: true, interactive: false, signal: stop.signal })
      .then((out) => setS({ out }), (e: unknown) => { if (!stop.signal.aborted) setS({ fault: toFault(e) }); });
    return () => stop.abort();
  }, [key]);
  if (s.out) return s.out.lines.length ? <CommandLines out={s.out} onLeave={onLeave} /> : <p className="text-small text-soft">{c('help.noCommand')}</p>;
  // The question itself is more important than its explanation, so a fault here stays small.
  return s.fault ? <p role="status" className="text-small text-soft">{s.fault.message}</p> : <Skeleton shape="text" count={2} />;
}

/**
 * The command behind a click, for a dialog or an entry of a list. Nothing at all if the action has no counterpart.
 * It opens on request, and always in learning mode. `onLeave` closes the dialog around it.
 */
export function CommandBehind({ action, input, name, onLeave }: { action: string; input?: unknown; name?: string; onLeave?: () => void }) {
  const c = useCore();
  const known = useStore(help, (h) => !!h?.commands.includes(action));
  const always = useStore(help, (h) => !!h?.learning);
  const [asked, setOpen] = useState<boolean | null>(null);
  if (!known) return null;
  const open = asked ?? always;
  return (
    <div>
      <Button small variant="quiet" aria-expanded={open} onClick={() => setOpen(!open)}>{c(open ? 'help.hide' : 'help.show')}</Button>
      {open && <div className="mt-1"><Ask action={action} input={input} name={name} onLeave={onLeave} /></div>}
    </div>
  );
}
