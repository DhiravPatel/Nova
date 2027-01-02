import { tr } from '@/i18n';
import { localFault, toFault } from './fault.ts';
import { live, type RequestOptions } from './live.ts';
import { askConfirm, askIdentity, type Ask } from './questions.ts';
import { remember } from './recent.ts';
import { uuid } from './store.ts';

export interface WishOptions extends Omit<RequestOptions, 'confirm'> {
  /** Words for the question if the server asks for a confirmation. */
  ask?: Ask;
  /** Skips the question because the person has already confirmed this object in another way. */
  confirm?: { object: string };
  /** False: CONFIRM and IDENTITY come back as faults instead of opening a dialog. */
  interactive?: boolean;
}

/**
 * Sends one wish and returns the answer. Throws a NovaFault.
 * Asks for a confirmation or an identity check if the server wants one; if the
 * person declines, the fault has the code CANCELLED (see isCancelled).
 */
export async function wish<Out = unknown>(action: string, input: unknown = {}, opts: WishOptions = {}): Promise<Out> {
  const { ask: words, interactive = true, idem, ...rest } = opts;
  let confirm = opts.confirm;
  let mark = idem ?? (opts.reading ? undefined : uuid());
  for (;;) {
    const period = live.period;
    try {
      const out = (await live.request(action, input, { ...rest, confirm, idem: mark })) as Out;
      if (!opts.reading && interactive) remember(action, input);
      return out;
    } catch (e) {
      const f = toFault(e);
      if (f.code === 'SIGNED-OUT' && period === live.period) live.onSignedOut();
      if (f.code === 'LOCKED' && period === live.period) live.onLocked();
      if (!interactive || (f.code !== 'CONFIRM' && f.code !== 'IDENTITY')) throw f;
      if (f.code === 'CONFIRM') {
        const object = String(f.data?.['object'] ?? '');
        const text = words ?? { title: tr('core', 'confirm.title', { object }), body: tr('core', 'confirm.body'), verb: tr('core', 'confirm.verb'), keep: tr('core', 'confirm.keep') };
        if ((await askConfirm(f, { behind: { action, input }, ...text }, f.data?.['typed'] ? object : undefined)) !== 'yes') throw localFault('cancelled');
        confirm = { object };
      } else if (!(await askIdentity(String(f.data?.['action'] ?? action), words?.title))) {
        throw localFault('cancelled');
      }
      // The refused wish changed nothing, and its mark is bound to that refusal.
      mark = opts.reading ? undefined : uuid();
    }
  }
}
