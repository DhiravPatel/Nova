import { Funnel, X } from 'lucide-react';
import { useState } from 'react';
import { useT } from '@/i18n';
import { display } from '@/shared/names';
import { Button, Field, Form, IconButton, Popover, Select, TextInput } from '@/ui';
import type { Column, Filter, Op } from './types.ts';
import { textOf } from './work.tsx';

const ops: Op[] = ['is', 'is-not', 'less', 'at-most', 'more', 'at-least', 'contains', 'begins', 'ends', 'one-of', 'empty', 'not-empty'];
const words: Op[] = ['contains', 'begins', 'ends'];
const order: Op[] = ['less', 'at-most', 'more', 'at-least'];
const fits = (c: Column | undefined, op: Op) => (words.includes(op) ? c?.class === 'text' || c?.class === 'json' || c?.class === 'other' : order.includes(op) ? c?.class !== 'bool' && c?.class !== 'json' && c?.class !== 'binary' : true);
const bare = (op: Op) => op === 'empty' || op === 'not-empty';

/** Several filters that all have to be true. */
export function Filters({ columns, value, onChange }: { columns: Column[]; value: Filter[]; onChange: (f: Filter[]) => void }) {
  const t = useT('dbs');
  const [open, setOpen] = useState(false);
  const [column, setColumn] = useState(columns[0]?.name ?? '');
  const [asked, setOp] = useState<Op>('is');
  const [text, setText] = useState('');
  const col = columns.find((c) => c.name === column);
  const op = fits(col, asked) ? asked : 'is';
  const say = (f: Filter) => t(`filter.say.${f.op}`, { column: display(f.column), value: f.op === 'one-of' ? (f.values ?? []).map(textOf).join(', ') : textOf(f.value) === '' ? t('value.empty') : display(textOf(f.value)).slice(0, 60) });
  const add = () => {
    onChange([...value, { column, op, value: bare(op) || op === 'one-of' ? null : text, ...(op === 'one-of' && { values: text.split(',').map((s) => s.trim()).filter(Boolean) }) }]);
    setOpen(false);
    setText('');
  };
  return (
    <div role="group" aria-label={t('filter.title')} className="flex min-w-0 flex-wrap items-center gap-2">
      <Popover label={t('filter.add')} open={open} onOpenChange={setOpen} trigger={<Button small icon={Funnel}>{t('filter.add')}</Button>}>
        <Form submit={t('filter.apply')} onSubmit={add} onCancel={() => setOpen(false)}>
          <Field label={t('filter.column')} required><Select label={t('filter.column')} value={column} onChange={setColumn} options={columns.map((c) => ({ value: c.name, label: display(c.name), hint: c.type }))} /></Field>
          <Field label={t('filter.how')} required><Select<Op> label={t('filter.how')} value={op} onChange={setOp} options={ops.filter((x) => fits(col, x)).map((x) => ({ value: x, label: t(`filter.op.${x}`) }))} /></Field>
          {!bare(op) && <Field label={t('filter.value')} required={op !== 'is' && op !== 'is-not'} hint={op === 'one-of' ? t('filter.oneOfHint') : undefined}><TextInput autoFocus value={text} onChange={setText} /></Field>}
        </Form>
      </Popover>
      {value.map((f, i) => (
        <span key={i} className="inline-flex max-w-full min-w-0 items-center rounded-md border border-edge bg-tint pl-2 text-small"><span className="truncate">{say(f)}</span><IconButton small icon={X} label={t('filter.remove', { filter: say(f) })} onClick={() => onChange(value.filter((_, n) => n !== i))} /></span>
      ))}
    </div>
  );
}
