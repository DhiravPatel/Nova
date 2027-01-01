import { useT } from '@/i18n';
import { can, format, openApp, useWindow } from '@/sdk';
import { Button, CodeBlock, Disclosure, Notice, PlainTable, Time, type Tone } from '@/ui';
import { has, openService, short, useShop } from './shop.tsx';
import type { Done, Run } from './types.ts';

const tones: Record<string, Tone> = { worked: 'success', partly: 'warning', failed: 'danger', interrupted: 'danger', nothing: 'warning' };

/** How a change ended, and everything that is left to decide. */
export function Result({ run: r, done, onClose }: { run: Run; done?: Done; onClose?: () => void }) {
  const t = useT('packages');
  const { setParams } = useWindow();
  const held = r.brought.filter((b) => b.held), came = r.brought.filter((b) => !b.held);
  const stays = [...new Set([...(done?.failed ?? [])])];
  return (
    <Notice tone={tones[r.result] ?? 'info'} title={t(`result.${r.result || 'interrupted'}`, { do: r.do, count: r.parts.length })} onClose={onClose}>
      <div className="flex flex-col gap-2 text-ink">
        {r.problem && <p>{r.problem.message} {r.problem.next}</p>}
        {r.broken.map((b) => <Broken key={b.unit} b={b} />)}
        {r.quiet.length > 0 && <p>{t('result.quiet', { count: r.quiet.length, ports: r.quiet.join(', ') })}</p>}
        {r.ssh === 'failed' && <p className="font-semibold">{t('result.sshFailed')}</p>}
        {r.ssh === 'ok' && <p>{t('result.sshOk')}</p>}
        {stays.map((u) => <p key={u}>{t('result.notBack', { name: short(u) })} {has('services') && <Button small onClick={() => openService(u, 'log')}>{t('log.open')}</Button>}</p>)}
        {held.length > 0 && (
          <div>
            <p>{t('result.held', { count: held.length })}</p>
            <div className="mt-1 flex flex-wrap gap-2">{held.map((b) => (has('services') ? <Button key={b.name} small onClick={() => openService(b.name)}>{t('result.look', { name: short(b.name) })}</Button> : <span key={b.name}>{short(b.name)}</span>))}</div>
          </div>
        )}
        {came.length > 0 && <p>{t('result.came', { count: came.length, names: came.map((b) => short(b.name)).join(', ') })}</p>}
        {r.opened.length > 0 && <p>{t('result.opened', { count: r.opened.length, ports: r.opened.join(', ') })}</p>}
        {r.settings.length > 0 && (
          <div>
            <p className="font-semibold">{t('settings.title', { count: r.settings.length })}</p>
            <ul className="flex flex-col gap-2">{r.settings.map((s) => (
              <li key={s.file} className="flex flex-wrap items-center gap-2">
                <span className="min-w-0"><span className="font-mono">{s.file}</span> <span className="text-soft">{t(s.kept ? 'settings.mine' : 'settings.new', { other: s.other })}</span></span>
                {has('editor') && <Button small onClick={() => openApp('editor', { files: [s.file, s.other] })}>{t('settings.open')}</Button>}
              </li>
            ))}</ul>
          </div>
        )}
        {r.do === 'remove' && r.left.length > 0 && <Left list={r.left} />}
        {r.do === 'remove' && r.kept && r.result !== 'nothing' && <p>{t('result.kept')}</p>}
        {r.copies.length > 0 && <p>{t('result.copies', { count: r.copies.length })}</p>}
        {(r.do === 'update' || r.do === 'back') && r.parts.length > 0 && (
          <div><Button small onClick={() => setParams({ tab: 'restarts' })}>{t(done?.server ? 'result.server' : 'result.restarts')}</Button></div>
        )}
      </div>
    </Notice>
  );
}

export function Left({ list }: { list: Run['left'] }) {
  const t = useT('packages');
  return (
    <div>
      <p className="font-semibold">{t('left.title')}</p>
      <ul>{list.map((f) => <li key={f.path}><span className="font-mono">{f.path}</span> · {format.bytes(f.size)} · {t('left.changed')} <Time at={f.changed} /></li>)}</ul>
    </div>
  );
}

/** PKG-04-E1: a service that ran before and does not now. */
function Broken({ b }: { b: Run['broken'][number] }) {
  const t = useT('packages');
  const { plan, stop } = useShop();
  return (
    <div>
      <p className="font-semibold">{b.problem.message}</p>
      <p className="text-soft">{b.problem.next}</p>
      <div className="mt-1 flex flex-wrap gap-2">
        {b.back.length > 0 && can('packages.install') && <Button small disabledReason={stop} onClick={() => plan({ do: 'back', packages: b.back })}>{t('back.go', { count: b.back.length, name: b.back[0]!.name })}</Button>}
        {has('services') && <Button small onClick={() => openService(b.unit, 'log')}>{t('log.open')}</Button>}
      </div>
    </div>
  );
}

/** Names and versions of one change, and its log. */
export function Parts({ run }: { run: Run }) {
  const t = useT('packages');
  return (
    <div className="flex flex-col gap-3">
      {run.parts.length > 0 && <PlainTable label={t('parts.label')} head={[t('parts.name'), t('parts.before'), t('parts.after')]} rows={run.parts.map((p) => ({ key: `${p.name} ${p.arch}`, cells: [p.name, p.from || t('parts.none'), p.to || t('parts.none')] }))} />}
      {run.log.length > 0 && <Disclosure title={t('log.title')}><CodeBlock label={t('log.title')} text={run.log.join('\n')} wrap /></Disclosure>}
    </div>
  );
}
