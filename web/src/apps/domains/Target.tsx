import { AppWindow, ArrowRightLeft, Box, Folder, Plug, Rocket } from 'lucide-react';
import { useT } from '@/i18n';
import { useWish } from '@/sdk';
import { display } from '@/shared/names';
import { Checkbox, Combobox, Field, Notice, NumberInput, Select, State, Switch, TextInput, View } from '@/ui';
import type { Target, TargetKind, Targets } from './types.ts';

const kinds = ['release', 'app', 'container', 'port', 'folder', 'redirect'] as const;
/** Kinds that can share the requests of a route. */
export const spreadable = (k: TargetKind) => k === 'app' || k === 'container' || k === 'port';
const icons = { release: Rocket, app: AppWindow, container: Box, port: Plug, folder: Folder, redirect: ArrowRightLeft };
export const useTargets = () => useWish<Targets>('domains.targets', {}, { on: ['project.*', 'container.*', 'service.*', 'app.*', 'release.*'], keep: true });

/** Only the fields that belong to the kind, as the server takes them. */
export function cleanTarget(x: Target): Target {
  switch (x.kind) {
    case 'release': return { kind: 'release', app: x.app, env: x.env };
    case 'closed': return { kind: 'closed' };
    case 'last': return { kind: 'last', title: x.title, text: x.text };
    case 'app': return { kind: 'app', project: x.project, service: x.service };
    case 'container': return { kind: 'container', container: x.container, port: x.port };
    case 'port': return { kind: 'port', port: x.port };
    case 'folder': return { kind: 'folder', folder: x.folder?.trim().replace(/(.)\/+$/, '$1'), ...(x.whole && { whole: true }) };
    case 'redirect': return { kind: 'redirect', to: x.to?.trim(), ...(x.permanent && { permanent: true }) };
  }
}

/** The first application of the project, or whatever there is, so that most people change nothing. */
export function firstTarget(d: Targets, wish: Partial<Target> & { project?: string; service?: string }): Target {
  const release = wish.app ? d.releases.find((r) => r.app === wish.app && (!wish.env || r.env === wish.env)) : undefined;
  if (release) return { kind: 'release', app: release.app, env: release.env };
  if (wish.container) return { kind: 'container', container: wish.container, port: wish.port ?? d.containers.find((c) => c.name === wish.container)?.ports[0] };
  if (wish.port) return { kind: 'port', port: wish.port };
  const app = d.apps.find((a) => (!wish.project || a.project === wish.project) && (!wish.service || a.service === wish.service)) ?? (wish.project ? undefined : d.apps[0]);
  if (app) return { kind: 'app', project: app.project, service: app.service };
  const c = d.containers.find((x) => x.ports.length > 0);
  if (c) return { kind: 'container', container: c.name, port: c.ports[0] };
  return { kind: 'port', port: d.ports[0]?.port };
}

/** Where visitors are led, with what the server knows about it now. */
export function TargetFields({ value: x, several, onChange }: { value: Target; several?: boolean; onChange: (t: Target) => void }) {
  const t = useT('dom');
  const state = useTargets();
  const kindOf = (kind: TargetKind, d: Targets): Target => {
    if (kind === 'release') { const r = d.releases[0]; return { kind, app: r?.app, env: r?.env }; }
    if (kind === 'app') { const a = d.apps[0]; return { kind, project: a?.project, service: a?.service }; }
    if (kind === 'container') { const c = d.containers[0]; return { kind, container: c?.name, port: c?.ports[0] }; }
    return { kind, port: kind === 'port' ? d.ports[0]?.port : undefined };
  };
  return (
    <View state={state} skeleton="text">
      {(d) => {
        const app = d.apps.find((a) => a.project === x.project && a.service === x.service);
        const container = d.containers.find((c) => c.name === x.container);
        const release = d.releases.find((r) => r.app === x.app && r.env === x.env);
        const port = d.ports.find((p) => p.port === x.port);
        const apps = d.apps.map((a) => ({ value: `${a.project} ${a.service}`, label: t('target.appName', { service: display(a.service), project: display(a.projectName) }), hint: t(a.running ? 'target.appRuns' : 'target.appStopped', { port: String(a.port) }) }));
        return (
          <div className="flex flex-col gap-4">
            <Field label={t('target.label')} required hint={t(`target.kind.${x.kind}Hint`)}>
              <Select<TargetKind> label={t('target.label')} value={x.kind} onChange={(kind) => onChange(kindOf(kind, d))} options={kinds.filter((k) => (!several || spreadable(k)) && (k !== 'release' || d.releases.length > 0 || x.kind === k)).map((value) => ({ value, label: t(`target.kind.${value}`), icon: icons[value] }))} />
            </Field>
            {x.kind === 'release' && (d.releases.length ? (
              <Field label={t('target.release')} required hint={release && <State tone={release.live ? 'success' : 'neutral'}>{t(release.live ? 'target.releaseLive' : 'target.releaseEmpty')}</State>}>
                <Select label={t('target.release')} value={x.app ? `${x.app} ${x.env}` : ''} onChange={(v) => { const at = v.indexOf(' '); onChange({ kind: 'release', app: v.slice(0, at), env: v.slice(at + 1) }); }}
                  options={d.releases.map((r) => ({ value: `${r.app} ${r.env}`, label: t('target.releaseName', { name: display(r.name), env: display(r.label || r.env) }), hint: display(r.projectName) }))} />
              </Field>
            ) : <Notice title={t('target.noReleases')}>{t('target.noReleasesBody')}</Notice>)}
            {x.kind === 'app' && (d.apps.length ? (
              <Field label={t('target.app')} required hint={app && <State tone={app.running ? 'success' : 'warning'}>{t(app.running ? 'target.appRuns' : 'target.appStopped', { port: String(app.port) })}</State>}>
                <Select label={t('target.app')} value={x.project ? `${x.project} ${x.service}` : ''} onChange={(v) => { const at = v.indexOf(' '); onChange({ kind: 'app', project: v.slice(0, at), service: v.slice(at + 1) }); }} options={apps} />
              </Field>
            ) : <Notice title={t('target.noApps')}>{t('target.noAppsBody')}</Notice>)}
            {x.kind === 'container' && (d.containers.length ? (
              <>
                <Field label={t('target.container')} required>
                  <Select label={t('target.container')} value={x.container ?? ''} onChange={(name) => onChange({ kind: 'container', container: name, port: d.containers.find((c) => c.name === name)?.ports[0] })} options={d.containers.map((c) => ({ value: c.name, label: display(c.name) }))} />
                </Field>
                <Field label={t('target.inside')} required hint={container?.ports.length ? t('target.insideKnown', { list: container.ports.join(', ') }) : t('target.insideHint')} check={() => portProblem(x.port, t)}><NumberInput value={x.port ?? null} onChange={(v) => onChange({ ...x, port: v ?? undefined })} min={1} max={65535} /></Field>
              </>
            ) : <Notice title={t('target.noContainers')}>{t('target.noContainersBody')}</Notice>)}
            {x.kind === 'port' && (
              <Field label={t('target.port')} required check={() => portProblem(x.port, t)} hint={x.port ? <State tone={port ? 'success' : 'warning'}>{port ? t('target.portUsed', { program: display(port.program) }) : t('target.portSilent', { port: String(x.port) })}</State> : undefined}>
                <Combobox mono value={x.port ? String(x.port) : ''} onChange={(v) => { const n = Number(v.replace(/\D/g, '')); onChange({ kind: 'port', port: n || undefined }); }} options={d.ports.map((p) => ({ value: String(p.port), label: String(p.port), hint: display(p.program) }))} />
              </Field>
            )}
            {x.kind === 'folder' && (
              <>
                <Field label={t('target.folder')} required hint={t('target.folderHint')} check={() => (!x.folder?.trim() || /^\/[^/]/.test(x.folder.trim()) ? null : t('target.folderWrong'))}>
                  <Combobox mono value={x.folder ?? ''} onChange={(folder) => onChange({ ...x, folder })} options={d.folders.map((f) => ({ value: f, label: display(f) }))} />
                </Field>
                <Checkbox label={t('target.whole')} hint={t('target.wholeHint')} checked={!!x.whole} onChange={(whole) => onChange({ ...x, whole })} />
              </>
            )}
            {x.kind === 'redirect' && (
              <>
                <Field label={t('target.to')} required hint={t('target.toHint')} check={() => (!x.to?.trim() || /^(https?:\/\/[^\s/]+\S*|\/\S*)$/i.test(x.to.trim()) ? null : t('target.toWrong'))}><TextInput mono value={x.to ?? ''} onChange={(to) => onChange({ ...x, to })} /></Field>
                <PermanentSwitch value={!!x.permanent} onChange={(permanent) => onChange({ ...x, permanent })} />
              </>
            )}
          </div>
        );
      }}
    </View>
  );
}
const portProblem = (p: number | undefined, t: ReturnType<typeof useT>) => (p === undefined || (Number.isInteger(p) && p >= 1 && p <= 65535) ? null : t('target.portWrong'));

/** Temporary comes first, because browsers never forget a permanent one. */
export function PermanentSwitch({ value, onChange }: { value: boolean; onChange: (v: boolean) => void }) {
  const t = useT('dom');
  return (
    <div className="flex flex-col gap-2">
      <Switch label={t('redirect.permanent')} hint={t('redirect.permanentHint')} checked={value} onChange={onChange} />
      {value && <Notice tone="warning">{t('redirect.permanentWarn')}</Notice>}
    </div>
  );
}
