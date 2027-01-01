import { Facet } from '@codemirror/state';
import { Vim, vim } from '@replit/codemirror-vim';
import type { Modal } from './codemirror.ts';

// Modal editing with registers, repetitions and macros (EDT-15). The commands
// for files are those of NOVA; the library itself never touches a file. Each
// window has its own, so they are found through the text that is written in.
type Run = Parameters<Modal['keys']>[0];
const runs = Facet.define<Run>();
const of = (cm: { cm6?: { state: { facet(f: typeof runs): readonly Run[] } } }) => cm.cm6?.state.facet(runs)[0];
Vim.defineEx('write', 'w', (cm) => of(cm)?.save());
Vim.defineEx('quit', 'q', (cm) => of(cm)?.close());
Vim.defineEx('wq', 'wq', (cm) => of(cm)?.save());
Vim.defineEx('xit', 'x', (cm) => of(cm)?.save());

export const modal: Modal = { keys: (run) => [vim({ status: true }), runs.of(run)] };
