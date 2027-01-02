import { useCallback, useEffect, useRef, useState } from 'react';
import { useT } from '@/i18n';
import { ask, format, isCancelled, notify, notifyFault, toFault, wish } from '@/sdk';
import { Button, Dialog } from '@/ui';
import type { Doc } from './docs.ts';
import type { Engine } from './engine.ts';
import { below } from './Jump.tsx';
import { baseName } from './types.ts';

interface Out { tool: string; text: string; range: 'all' | 'changed' | 'none'; choices: string[] }
type Asking = { kind: 'tool'; names: string[]; answer: (tool: string | null) => void } | { kind: 'change'; doc: Doc; tool: string; before: string; after: string; answer: (ok: boolean) => void };

const get = (k: string, root: string) => { try { return localStorage.getItem(`nova.editor.${k}:${root}`); } catch { return null; } };
const put = (k: string, root: string, v: string) => { try { localStorage.setItem(`nova.editor.${k}:${root}`, v); } catch { /* It then holds for this visit only. */ } };
/** Whether the person wants the tool of this project to work before every saving. */
export const formatsOnSave = (root: string | null): boolean => !!root && get('format-on-save', root) === '1';
export const setFormatsOnSave = (root: string, on: boolean): void => put('format-on-save', root, on ? '1' : '');

/** The project's own tool gets the text and gives one back; the file is never touched by it (EDT-08). */
export function useFormat({ engine, root, trusted, trust }: { engine: Engine | null; root: string | null; trusted: boolean; trust: () => Promise<boolean> }) {
  const t = useT('edt');
  const [asking, setAsking] = useState<Asking | null>(null);
  /** `saving`: it belongs to a save, so whatever goes wrong must not stop that. */
  const run = useCallback(async (doc: Doc, saving = false): Promise<void> => {
    const file = root ? below(root, doc.path) : null;
    if (!engine || !root || !file || doc.raised || doc.dep) return saving ? undefined : void notify({ text: t(doc.raised ? 'format.system' : 'format.noProject') });
    if (!trusted) {
      if (saving) return;
      if ((await ask({ title: t('format.trust'), body: t('help.trustBody'), verb: t('help.trustProject'), keep: t('tasks.notNow') })) !== 'yes' || !(await trust())) return;
    }
    let tool = get('format-tool', root) ?? '';
    let range = 'auto';
    try {
      for (let i = 0; i < 4; i++) {
        const text = engine.text(doc.path);
        const r = await wish<Out>('editor.format', { path: root, file, text, ...(tool ? { tool } : {}), range });
        if (!r.tool && r.choices.length) {
          if (tool && !r.choices.includes(tool)) { tool = ''; put('format-tool', root, ''); }
          const chosen = await new Promise<string | null>((answer) => setAsking({ kind: 'tool', names: r.choices, answer }));
          setAsking(null);
          if (!chosen) return;
          put('format-tool', root, (tool = chosen));
          continue;
        }
        if (!r.tool) return saving ? undefined : void notify({ text: t('format.none') });
        if (r.range === 'none') {
          if (saving || (await ask({ title: t('format.whole', { name: baseName(doc.path) }), body: t('format.wholeBody', { tool: r.tool }), verb: t('format.wholeVerb'), keep: t('format.leave') })) !== 'yes') return;
          range = 'all';
          continue;
        }
        if (r.text === text) return saving ? undefined : void notify({ text: t('format.already') });
        if (!get('format-seen', root)) {
          const ok = await new Promise<boolean>((answer) => setAsking({ kind: 'change', doc, tool: r.tool, before: text, after: r.text, answer }));
          setAsking(null);
          if (!ok) return;
          put('format-seen', root, '1');
        }
        // Typed on in the meantime: the answer is about another text.
        if (!engine.has(doc.path) || engine.text(doc.path) !== text) return saving ? undefined : void notify({ text: t('format.typed') });
        engine.replace(doc.path, r.text);
        if (!saving) notify({ text: t(r.range === 'changed' ? 'format.doneChanged' : 'format.done', { tool: r.tool }) });
        return;
      }
    } catch (e) {
      if (isCancelled(e)) return;
      const f = toFault(e);
      if (saving) notify({ key: 'edt-format', tone: 'warning', text: t('format.left', { said: f.message }) });
      else notifyFault(f);
    }
  }, [engine, root, trusted, trust, t]);
  const dialog = !asking ? null : asking.kind === 'tool' ? (
    <Dialog open onClose={() => asking.answer(null)} title={t('format.which')} description={t('format.whichBody', { names: format.list(asking.names) })}
      footer={<>{asking.names.map((n) => <Button key={n} onClick={() => asking.answer(n)}>{n}</Button>)}</>} />
  ) : <Change engine={engine!} {...asking} />;
  return { run, dialog };
}

function Change({ engine, doc, tool, before, after, answer }: { engine: Engine; doc: Doc; tool: string; before: string; after: string; answer: (ok: boolean) => void }) {
  const t = useT('edt');
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const c = engine.compare(box.current!, { theirs: before, mine: after, lang: doc.lang, label: { theirs: t('format.before'), mine: t('format.after'), keep: t('conflict.keep'), take: t('conflict.take') } });
    return () => c.dispose();
  }, [engine, before, after, doc.lang, t]);
  return (
    <Dialog open size="large" onClose={() => answer(false)} title={t('format.show', { tool, name: baseName(doc.path) })} description={t('format.showBody')}
      footer={<><Button onClick={() => answer(false)}>{t('format.leave')}</Button><Button variant="primary" onClick={() => answer(true)}>{t('format.verb')}</Button></>}>
      <div ref={box} className="relative h-[50dvh] overflow-hidden rounded-md border border-line [&>.cm-editor]:h-full" />
    </Dialog>
  );
}
