import { useState } from 'react';
import { useT } from '@/i18n';
import { useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Checkbox, Combobox, Field, Select, TextInput } from '@/ui';
import type { Cell, Input, Rows, Values } from './types.ts';
import { textOf } from './work.tsx';

export type Typed = Record<string, { text: string; none?: boolean } | undefined>;
const numeric = (s: string) => s.trim() !== '' && Number.isFinite(Number(s));
export const ready = (inputs: Input[], typed: Typed) => inputs.every((i) => typed[i.name]?.none || (i.kind === 'number' ? numeric(typed[i.name]?.text ?? '') : i.kind === 'text' || !i.kind || !!typed[i.name]?.text));
export const valuesOf = (inputs: Input[], typed: Typed): Values => Object.fromEntries(inputs.map((i): [string, Cell] => [i.name, typed[i.name]?.none ? null : (typed[i.name]?.text ?? '')]));

/** One field for each named input. The values travel beside the text and never become a part of it. */
export function InputFields({ c, inputs, typed, onChange }: { c: string; inputs: Input[]; typed: Typed; onChange: (t: Typed) => void }) {
  const t = useT('dbs');
  return inputs.map((i) => {
    const v = typed[i.name] ?? { text: '' };
    const put = (text: string) => onChange({ ...typed, [i.name]: { text } });
    const label = i.title || i.name;
    const free = !i.kind || i.kind === 'text';
    return (
      <div key={i.name} className="flex flex-col gap-1">
        <Field label={label} required={!free && !v.none} hint={i.example ? t('inputs.example', { value: i.example }) : undefined} check={() => (i.kind === 'number' && v.text && !numeric(v.text) ? t('value.number') : null)}>
          {i.kind === 'choice' ? <Select label={label} value={v.text} onChange={put} options={(i.options ?? []).map((x) => ({ value: x, label: x }))} />
            : i.kind === 'row' && i.from ? <PickRow c={c} from={i.from} label={label} value={v.text} onChange={put} />
              : <TextInput type={i.kind === 'date' ? 'date' : 'text'} inputMode={i.kind === 'number' ? 'decimal' : undefined} value={v.text} onChange={put} />}
        </Field>
        {free && <Checkbox label={t('inputs.none')} checked={!!v.none} onChange={(none) => onChange({ ...typed, [i.name]: { text: v.text, none } })} />}
      </div>
    );
  });
}

function PickRow({ c, from, label, value, onChange }: { c: string; from: NonNullable<Input['from']>; label: string; value: string; onChange: (v: string) => void }) {
  const [text, setText] = useState(value);
  const state = useWish<Rows>('databases.rows', { connection: c, schema: from.schema, name: from.table, filters: text && text !== value ? [{ column: from.show, op: 'contains', value: text }] : [], sort: [{ column: from.show, down: false }], rows: 50 }, { keep: true });
  const key = state.data?.columns.findIndex((x) => x.name === from.column) ?? -1;
  const show = state.data?.columns.findIndex((x) => x.name === from.show) ?? -1;
  const options = key < 0 ? [] : state.data!.rows.map((r) => ({ value: textOf(r[key]), label: display(show < 0 ? textOf(r[key]) : textOf(r[show])), hint: textOf(r[key]) }));
  return <Combobox strict label={label} value={text} options={options} onChange={(v) => { setText(v); onChange(options.some((x) => x.value === v) ? v : ''); }} />;
}
