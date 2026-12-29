import { useT } from '@/i18n';
import { useAction, useCan, useWish } from '@/sdk';
import { Button, Code, Dialog, KeyValue, Notice, Time, View } from '@/ui';
import { useWords } from './parts.tsx';
import type { Holder as H, Released } from './types.ts';

/** Two programs want the same port (PRV-06). */
export function Holder({ port, project, onClose }: { port: number; project?: string; onClose: () => void }) {
  const t = useT('prv');
  const words = useWords();
  const run = useCan('projects.run');
  const input = { port, ...(project && { project }) };
  const holder = useWish<H>('ports.holder', input, { everyMs: 3000, keep: true });
  const name = holder.data?.holder?.program ?? '';
  const stop = useAction<{ port: number; id: number; start: number; name: string; force?: boolean }, Released>('ports.release', {
    done: (r) => (r.again || r.port !== 'free' ? null : t('conflict.freed', { port: String(port) })), onDone: () => holder.retry(),
    ask: (x) => ({ title: t(x.force ? 'conflict.askForce' : 'conflict.ask', { name: x.name }), body: t(x.force ? 'conflict.askForceBody' : 'conflict.askBody', { port: String(port) }), verb: t('conflict.stop', { name: x.name }), keep: t('conflict.keep') }),
  });
  const move = useAction<{ project: string; from: number; to: number }>('ports.move', { done: (_, x) => t('conflict.moved', { port: String(x.to) }), onDone: onClose });
  return (
    <Dialog open onClose={onClose} title={t('conflict.title', { port: String(port) })}
      footer={<Button onClick={onClose}>{t('close')}</Button>}>
      <View state={holder} skeleton="text">
        {(h) => {
          const p = h.holder;
          const other = h.suggest ? t('conflict.other', { port: String(h.suggest) }) : '';
          return (
            <div className="flex flex-col gap-4">
              {h.state === 'free' ? <Notice tone="success" title={t('conflict.free', { port: String(port) })} />
                : h.state === 'waiting' ? <Notice title={t('conflict.waiting')}>{t('conflict.waitingBody')}</Notice>
                  : h.notice ? <Notice tone="warning" title={h.notice.message}>{h.notice.next}</Notice>
                    : h.can === 'stop' ? <Notice title={t(h.earlier ? 'conflict.earlier' : 'conflict.own')} />
                      : <Notice tone="warning" title={t(h.can === 'nova' ? 'conflict.nova' : 'conflict.unknown')} />}
              {p && !p.hidden && (
                <KeyValue items={[
                  { label: t('column.program'), value: words(p) },
                  ...(p.line ? [{ label: t('line'), value: <Code>{p.line}</Code> }] : []),
                  ...(p.id ? [{ label: t('number'), value: String(p.id) }] : []),
                  ...(p.account ? [{ label: t('account'), value: <Code>{p.account}</Code> }] : []),
                  ...(p.started ? [{ label: t('started'), value: <Time at={p.started} /> }] : []),
                  ...(p.project ? [{ label: t('project'), value: p.project.name }] : []),
                ]} />
              )}
              {h.supervisor && h.can === 'stop' && <p>{t('conflict.supervisor', { name: h.supervisor })}</p>}
              {h.state !== 'free' && other && <p>{other}</p>}
              <div className="flex flex-wrap gap-2">
                {h.state !== 'free' && project && h.setter && run && h.suggest > 0 && (
                  <Button variant="primary" busy={move.busy} onClick={() => move.run({ project, from: port, to: h.suggest })}>{t('conflict.move', { port: String(h.suggest) })}</Button>
                )}
                {h.can === 'stop' && p?.id && run && (
                  <>
                    <Button variant="danger" busy={stop.busy} onClick={() => stop.run({ port, id: p.id!, start: p.start!, name })}>{t('conflict.stop', { name })}</Button>
                    <Button variant="quiet" busy={stop.busy} onClick={() => stop.run({ port, id: p.id!, start: p.start!, name, force: true })}>{t('conflict.force')}</Button>
                  </>
                )}
              </div>
            </div>
          );
        }}
      </View>
    </Dialog>
  );
}
