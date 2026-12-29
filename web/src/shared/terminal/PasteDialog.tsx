import { useState } from 'react';
import { useT } from '@/i18n';
import { format } from '@/sdk';
import { Button, Dialog, Notice } from '@/ui';
import { checkPaste, clean, marks, type PasteCheck } from './paste.ts';

export interface PasteAsk {
  text: string;
  /** Runs after pasting, for "Run selection". */
  enter?: boolean;
}

/** Shows what would really arrive in the shell, before it does. */
export function PasteDialog({ ask, onPaste, onLines, onClose }: { ask: PasteAsk; onPaste: (text: string) => void; onLines: (lines: string[]) => void; onClose: () => void }) {
  const t = useT('trm');
  const [text, setText] = useState(ask.text);
  const c = checkPaste(text);
  const strange = c.hidden + c.controls > 0;
  const lines = text.replace(/\r\n?/g, '\n').replace(/\n+$/, '').split('\n');
  return (
    <Dialog open onClose={onClose} size="large" title={ask.enter ? t('paste.runTitle') : t('paste.title', { count: c.lines })}
      footer={<>
        <Button variant="quiet" onClick={onClose}>{t('paste.cancel')}</Button>
        {c.lines > 1 && !ask.enter && <Button onClick={() => onLines(lines)}>{t('paste.lines')}</Button>}
        {strange && <Button onClick={() => onPaste(text)}>{t('paste.anyway')}</Button>}
        {strange
          ? <Button variant="primary" onClick={() => setText(clean(text))}>{t('paste.clean')}</Button>
          : <Button variant="primary" autoFocus onClick={() => onPaste(text)}>{ask.enter ? t('paste.run') : t('paste.paste')}</Button>}
      </>}>
      <div className="flex flex-col gap-3">
        {strange && <Notice tone="warning">{c.hidden > 0 ? t('paste.hidden') : t('paste.controls')}</Notice>}
        <Facts check={c} />
        <Preview text={text} />
      </div>
    </Dialog>
  );
}

function Facts({ check: c }: { check: PasteCheck }) {
  const t = useT('trm');
  if (!c.risks.length && !c.runs) return null;
  return (
    <ul className="list-disc pl-5">
      {c.risks.map((r) => <li key={r}>{t(`paste.risk.${r}`)}</li>)}
      {c.runs && <li>{t('paste.runs')}</li>}
    </ul>
  );
}

const SHOWN = 20_000;
function Preview({ text }: { text: string }) {
  const t = useT('trm');
  const part = text.length > SHOWN ? text.slice(0, SHOWN) : text;
  return (
    <>
      <pre tabIndex={0} aria-label={t('paste.preview')} className="max-h-[40dvh] overflow-auto rounded-md border border-line bg-sunken p-3 text-small whitespace-pre-wrap [overflow-wrap:anywhere]">
        {marks(part).map((m, i) =>
          m.kind === 'text' ? m.text
            : m.kind === 'risk' ? <mark key={i} className="bg-transparent font-semibold text-warning underline decoration-2 underline-offset-2">{m.text}</mark>
              : <mark key={i} title={t(m.kind === 'hidden' ? 'paste.hiddenOne' : 'paste.controlOne')} className="mx-px rounded-sm border border-danger bg-transparent px-1 text-danger">{m.name}</mark>)}
      </pre>
      {part !== text && <p className="text-small text-soft">{t('paste.more', { shown: format.number(SHOWN), total: format.number(text.length) })}</p>}
    </>
  );
}
