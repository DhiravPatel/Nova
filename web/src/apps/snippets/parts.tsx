import { useT } from '@/i18n';
import { can, useWish } from '@/sdk';
import { Combobox, NumberInput, PasswordInput, Select, State, TextInput } from '@/ui';
import type { Blank, Risk } from './types.ts';

const tones = { View: 'success', Change: 'info', Disrupt: 'warning', Destroy: 'danger', Critical: 'danger' } as const;
export function RiskOf({ risk }: { risk: Risk }) {
  const t = useT('rbk');
  return <State tone={tones[risk]}>{t(`risk.${risk}`)}</State>;
}
/** Why NOVA judges a command so. */
export function Why({ why }: { why: string[] }) {
  const t = useT('rbk');
  const known = why.filter((w) => t.has(`why.${w}`));
  return known.length ? <ul className="list-disc ps-5 text-soft">{known.map((w) => <li key={w}>{t(`why.${w}`)}</li>)}</ul> : null;
}

/** One blank, with what exists on this server where its kind is known. */
export function BlankInput({ blank: b, value, onChange }: { blank: Blank; value: string; onChange: (v: string) => void }) {
  const projects = useWish<{ projects: { id: string; name: string }[] }>('projects.list', {}, { enabled: b.kind === 'project' && can('projects.read') });
  const containers = useWish<{ rows: { name: string; image?: string }[] }>('containers.list', {}, { enabled: b.kind === 'container' && can('containers.read') });
  const services = useWish<{ services: { unit: string; name: string }[] }>('services.list', {}, { enabled: b.kind === 'service' && can('services.read') });
  switch (b.kind) {
    case 'number': return <NumberInput value={value === '' ? null : Number(value)} onChange={(v) => onChange(v === null ? '' : String(v))} />;
    case 'choice': return <Select value={value} onChange={onChange} options={(b.options ?? []).map((o) => ({ value: o, label: o }))} />;
    case 'project': return <Select value={value} onChange={onChange} options={[...(value && !projects.data?.projects.some((p) => p.id === value) ? [{ value, label: value }] : []), ...(projects.data?.projects ?? []).map((p) => ({ value: p.id, label: p.name }))]} />;
    case 'container': return <Combobox mono value={value} onChange={onChange} options={(containers.data?.rows ?? []).map((c) => ({ value: c.name, label: c.name, hint: c.image }))} />;
    case 'service': return <Combobox mono value={value} onChange={onChange} options={(services.data?.services ?? []).map((s) => ({ value: s.unit, label: s.unit, hint: s.name }))} />;
    case 'secret': return <PasswordInput value={value} onChange={onChange} autoComplete="off" />;
    default: return <TextInput mono={b.kind !== 'text'} value={value} onChange={onChange} />;
  }
}
