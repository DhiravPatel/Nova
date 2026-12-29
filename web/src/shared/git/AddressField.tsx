import { useT } from '@/i18n';
import { Field, TextInput } from '@/ui';

/** Whether a text looks like an address that NOVA can use; the server decides. */
const fits = (v: string) => /^(https:\/\/|ssh:\/\/)\S+$/.test(v) || /^([\w.@+-]+@)?[\w.-]+:[^\s:]\S*$/.test(v);

export function AddressField({ value, onChange, error }: { value: string; onChange: (v: string) => void; error?: string }) {
  const t = useT('git');
  return (
    <Field label={t('address.label')} hint={t('address.hint')} required error={error} check={() => (value.trim() && !fits(value.trim()) ? t('address.wrong') : null)}>
      <TextInput mono autoFocus value={value} onChange={onChange} />
    </Field>
  );
}
