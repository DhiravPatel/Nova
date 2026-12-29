import { useState } from 'react';
import { listApps, openApp } from '@/sdk/apps.ts';
import { useAction } from '@/sdk/action.ts';
import { useCan, useMe } from '@/sdk/me.ts';
import { refreshMe } from '@/sdk/session.ts';
import { store, useStore } from '@/sdk/store.ts';
import { wish } from '@/sdk/wish.ts';
import { useCore } from '@/ui/base.ts';
import { Button, Choice, Dialog, Field, Form, LinkButton, TextInput } from '@/ui';

const known = ['production', 'staging', 'test', 'personal'] as const;
type Known = (typeof known)[number];
/** Clearly different, and each readable below white text. */
export const colours = { graphite: '#4a5766', blue: '#2257b8', teal: '#0e7077', green: '#1f7a43', amber: '#8a5a00', orange: '#b54708', red: '#b42318', magenta: '#a81e6b' };
type Colour = keyof typeof colours;
const byLabel: Record<Known | 'custom', Colour> = { production: 'red', staging: 'amber', test: 'teal', personal: 'blue', custom: 'graphite' };

export const isKnown = (l: string): l is Known => (known as readonly string[]).includes(l.toLowerCase());
export const patternOf = (label: string) => (isKnown(label) ? label.toLowerCase() : 'custom');
export const colourOf = (s: { colour: string; label: string }) => colours[s.colour as Colour] ?? colours[byLabel[patternOf(s.label) as Known]];

export function useServer() {
  const c = useCore();
  const { server } = useMe();
  return { name: server.name, label: isKnown(server.label) ? c(`server.labels.${server.label.toLowerCase()}`) : server.label, pattern: patternOf(server.label), production: server.production, version: server.version };
}

/** Pattern, colour and text of the server. Always all three. */
export function ServerMark({ withName }: { withName?: boolean }) {
  const s = useServer();
  return (
    <span className="flex min-w-0 items-center gap-1.5">
      <span aria-hidden className="server-pattern h-4 w-5 shrink-0 rounded-sm" data-pattern={s.pattern} />
      {withName && <span className="truncate font-semibold">{s.name}</span>}
      <span className={s.production ? 'shrink-0 rounded-sm bg-server px-1.5 text-small font-semibold text-[#fff]' : 'shrink-0 text-small text-soft'}>{s.label}</span>
    </span>
  );
}

export const serverDialog = store(false);
const checklist = store(false);

export function ServerDialog() {
  const c = useCore();
  const open = useStore(serverDialog);
  const s = useServer();
  const me = useMe();
  const may = useCan('server.settings');
  const close = () => serverDialog.set(false);
  return (
    <>
      <Dialog open={open} onClose={close} title={may ? c('server.title') : c('server.mark', { name: s.name, label: s.label })} description={c('server.body')}>
        {may ? <MarkForm onClose={close} /> : <p>{c('server.account', { name: me.person.name })} {c('server.version', { version: s.version })}</p>}
      </Dialog>
      <Checklist />
    </>
  );
}

interface MarkInput {
  name: string;
  label: string;
  colour: string;
}
function MarkForm({ onClose }: { onClose: () => void }) {
  const c = useCore();
  const { server } = useMe();
  const [name, setName] = useState(server.name);
  const [label, setLabel] = useState<Known | 'custom'>(patternOf(server.label) as Known);
  const [custom, setCustom] = useState(isKnown(server.label) ? '' : server.label);
  const [colour, setColour] = useState(server.colour in colours ? server.colour : byLabel[label]);
  const save = useAction<MarkInput, { before: MarkInput }>('server.label.set', {
    faults: 'inline',
    done: (_, i) => c('server.saved', { name: i.name, label: isKnown(i.label) ? c(`server.labels.${i.label}`) : i.label }),
    undo: (out) => async () => {
      await wish('server.label.set', out.before);
      await refreshMe();
    },
    onDone: (_, i) => {
      void refreshMe();
      onClose();
      if (i.label === 'production' && !server.production) checklist.set(true);
    },
  });
  return (
    <Form submit={c('server.save')} onCancel={onClose} busy={save.busy} fault={save.fault} onSubmit={() => save.run({ name: name.trim(), label: label === 'custom' ? custom.trim() : label, colour })}>
      <Field label={c('server.name')} hint={c('server.nameHint')} required check={() => (name.trim().length > 40 ? c('server.nameLong') : null)}>
        <TextInput value={name} onChange={setName} />
      </Field>
      <Field label={c('server.label')} required>
        <Choice label={c('server.label')} value={label} onChange={(v) => { setLabel(v); setColour(byLabel[v]); }}
          options={[...known, 'custom' as const].map((v) => ({ value: v, label: c(`server.labels.${v}`), hint: v === 'production' ? c('server.productionHint') : undefined }))} />
      </Field>
      {label === 'custom' && <Field label={c('server.custom')} required check={() => (custom.trim().length > 20 ? c('server.customLong') : null)}><TextInput value={custom} onChange={setCustom} /></Field>}
      <fieldset>
        <legend className="mb-1 font-semibold">{c('server.colour')}</legend>
        <div className="flex flex-wrap gap-2">
          {(Object.keys(colours) as Colour[]).map((k) => (
            <label key={k} className="flex min-h-8 items-center gap-1.5 rounded-md border border-line px-2 has-checked:border-accent has-checked:bg-tint has-focus-visible:outline-2 has-focus-visible:outline-accent touch:min-h-11">
              <input type="radio" name="colour" value={k} checked={colour === k} onChange={() => setColour(k)} className="sr-only" />
              <span aria-hidden className="server-pattern size-4 rounded-sm" data-pattern={label} style={{ backgroundColor: colours[k] }} />{c(`server.colours.${k}`)}
            </label>
          ))}
        </div>
      </fieldset>
    </Form>
  );
}

function Checklist() {
  const c = useCore();
  const open = useStore(checklist);
  const close = () => checklist.set(false);
  const items = [['backups', 'BKP'], ['factor', 'IAM'], ['alerts', 'ALR']] as const;
  return (
    <Dialog open={open} onClose={close} size="small" title={c('server.checklist')} description={c('server.checklistBody')} footer={<Button variant="primary" onClick={close}>{c('server.understood')}</Button>}>
      <ol className="list-decimal space-y-2 pl-5">
        {items.map(([k, module]) => {
          const app = listApps().find((a) => a.module === module);
          return <li key={k}>{app ? <LinkButton onClick={() => { close(); openApp(app.id); }}>{c(`server.${k}`)}</LinkButton> : c(`server.${k}`)}</li>;
        })}
      </ol>
    </Dialog>
  );
}
