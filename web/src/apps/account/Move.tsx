import { useState } from 'react';
import { useT } from '@/i18n';
import { format, useAction, useCan, useWish } from '@/sdk';
import { Button, CodeBlock, Dialog, Notice, Progress, Section, State } from '@/ui';
import type { MoveAsk, MoveState } from './types.ts';

interface Link { url: string; until: string; name: string }

/** For a person whose passkey does not work at NOVA's new address (IAM-16). */
export function MoveMine({ move }: { move: MoveAsk }) {
  const t = useT('iam');
  const [link, setLink] = useState<Link>();
  const get = useAction<Record<string, never>, Link>('iam.move.mine', { onDone: setLink });
  return (
    <>
      <Notice tone="warning" title={t('move.title', { host: move.host })} action={{ label: t('move.register'), run: () => void get.run({}) }}>{t(move.passkeys ? 'move.body' : 'move.bodyNumber')}</Notice>
      {link && <LinkDialog link={link} mine onClose={() => setLink(undefined)} />}
    </>
  );
}

function LinkDialog({ link, mine, onClose }: { link: Link; mine?: boolean; onClose: () => void }) {
  const t = useT('iam');
  return (
    <Dialog open onClose={onClose} title={mine ? t('move.linkMine') : t('move.linkOf', { name: link.name })} footer={mine ? <Button variant="primary" onClick={() => { window.open(link.url, '_blank', 'noopener'); onClose(); }}>{t('move.open')}</Button> : <Button variant="primary" onClick={onClose}>{t('move.close')}</Button>}>
      <div className="flex flex-col gap-3">
        <p>{mine ? t('move.linkMineBody') : t('move.linkBody', { name: link.name })}</p>
        <CodeBlock label={t('move.link')} text={link.url} wrap />
        <p className="text-small text-soft">{t('move.until', { time: format.dateTime(link.until) })}</p>
      </div>
    </Dialog>
  );
}

/** Who still has to register, for those who lead people. */
export function MoveProgress() {
  const may = useCan('people.manage');
  return may ? <Progressing /> : null;
}

function Progressing() {
  const t = useT('iam');
  const state = useWish<{ move: MoveState | null }>('iam.move.get', {}, { on: ['identity.*', 'session.started'] });
  const [link, setLink] = useState<Link>();
  const invite = useAction<{ person: string }, Link>('iam.move.invite', { invalidate: 'iam.move.get', onDone: setLink });
  const m = state.data?.move;
  if (!m) return null;
  const ready = m.people.length - m.missing;
  return (
    <Section title={t('move.progress', { host: m.host })}>
      <div className="flex flex-col gap-3">
        <Progress label={t('move.ready', { ready, all: m.people.length })} done={ready} total={m.people.length} />
        {m.late && <Notice tone="warning" title={m.late.message}>{t('move.late')}</Notice>}
        <ul className="flex flex-col gap-1">
          {m.people.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center justify-between gap-2 border-b border-line py-2 last:border-0">
              <span className="min-w-0 [overflow-wrap:anywhere]">{p.name}</span>
              <span className="flex flex-wrap items-center gap-2">
                <State tone={p.state === 'ready' ? 'success' : p.state === 'invited' ? 'busy' : 'warning'}>{t(`move.state.${p.state}`)}</State>
                {p.state !== 'ready' && <Button small busy={invite.busy} onClick={() => void invite.run({ person: p.id })} aria-label={t('move.inviteOf', { name: p.name })}>{t(p.state === 'invited' ? 'move.inviteAgain' : 'move.invite')}</Button>}
              </span>
            </li>
          ))}
        </ul>
      </div>
      {link && <LinkDialog link={link} onClose={() => setLink(undefined)} />}
    </Section>
  );
}
