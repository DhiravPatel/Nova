import { toFault, wish } from '@/sdk';
import type { FileInfo } from './types.ts';

/** What the server knows about a protected file (FIL-13). */
export interface Raised {
  /** Program that tests the content before saving. */
  checker?: string;
  /** sudo, ssh or start: a mistake could lock everybody out, so the test cannot be left out. */
  special?: string;
  service?: string;
  package?: string;
  /** A place for additions that no update touches. */
  beside?: string;
  reasonNeeded?: boolean;
}
export interface RaisedAnswer { reason: string; unchecked: boolean }
export interface KeptVersion { id: string; at: string; by: string; reason: string; size: number; version: string }
export interface RaisedWritten extends Raised { path: string; version: string; size: number; checked?: string; same?: boolean; /** The version from before, for the way back. */ kept?: string }

interface Protected extends Raised { path: string; content: string; version: string; size: number; modifiedAt: string; mode: string; owner: string }

const MARK = '\ufeff';
/** Text of the file as the editor shows it, or null if it cannot be written back exactly as it was. */
export function decode(content: string): { text: string; bom?: boolean; lineEnds: 'lf' | 'crlf' } | null {
  const bytes = Uint8Array.from(atob(content), (c) => c.charCodeAt(0));
  let text: string;
  try {
    text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes);
  } catch {
    return null;
  }
  const bom = text.startsWith(MARK);
  if (bom) text = text.slice(1);
  const pairs = text.split('\r\n').length - 1;
  const crlf = pairs > 0;
  if (text.split('\r').length - 1 !== pairs || (crlf && text.split('\n').length - 1 !== pairs)) return null;
  return { text: crlf ? text.replaceAll('\r\n', '\n') : text, ...(bom ? { bom } : {}), lineEnds: crlf ? 'crlf' : 'lf' };
}
export function encode(text: string, form: { bom?: boolean; lineEnds?: string }): string {
  const plain = text.replaceAll('\r\n', '\n');
  const bytes = new TextEncoder().encode((form.bom ? MARK : '') + (form.lineEnds === 'crlf' ? plain.replaceAll('\n', '\r\n') : plain));
  let s = '';
  for (let i = 0; i < bytes.length; i += 0x8000) s += String.fromCharCode(...bytes.subarray(i, i + 0x8000));
  return btoa(s);
}

/** Reads one protected file. The server checks the identity first. */
export async function readRaised(path: string): Promise<{ file: FileInfo; text: string; raised: Raised }> {
  const { content, checker, special, service, package: pack, beside, reasonNeeded, ...f } = await wish<Protected>('files.elevated.read', { path });
  const d = decode(content);
  const file: FileInfo = { path: f.path, size: f.size, version: f.version, modifiedAt: f.modifiedAt, mode: f.mode, owner: f.owner, writable: true, sure: true, exact: !!d, encoding: 'utf-8', bom: d?.bom, lineEnds: d?.lineEnds ?? 'lf' };
  const text = d?.text ?? new TextDecoder().decode(Uint8Array.from(atob(content), (c) => c.charCodeAt(0)));
  return { file, text, raised: { checker, special, service, package: pack, beside, reasonNeeded } };
}

export const lineOf = (e: unknown): number => Number(toFault(e).data?.['line']) || 0;
