import { localFault, NovaFault, toFault, type Fault } from './fault.ts';
import { transport } from './transport.ts';

export interface UploadOptions {
  onProgress?(sent: number, total: number): void;
  /** Messages of the server while and after the body arrives. */
  onMessage?(data: unknown): void;
  signal?: AbortSignal;
}

/**
 * Sends a file or a piece of one to POST /api/v1/up/{action}. The answer is one
 * JSON message per line; the last one is returned.
 */
export async function upload<Out = unknown>(action: string, input: unknown, body: Blob, o: UploadOptions = {}): Promise<Out> {
  let read = 0;
  let last: unknown;
  let fault: Fault | undefined;
  const take = (text: string, end: boolean) => {
    for (;;) {
      const at = text.indexOf('\n', read);
      const line = at < 0 ? (end ? text.slice(read) : '') : text.slice(read, at);
      if (at < 0 && !line.trim()) return;
      read = at < 0 ? text.length : at + 1;
      if (!line.trim()) continue;
      const m = JSON.parse(line) as { data?: unknown; error?: Fault };
      if (m && typeof m === 'object' && 'error' in m && m.error) fault = m.error;
      else {
        last = m && typeof m === 'object' && 'data' in m ? m.data : m;
        o.onMessage?.(last);
      }
    }
  };
  let r: { status: number; text: string };
  try {
    r = await transport().upload(`/api/v1/up/${encodeURIComponent(action)}?input=${encodeURIComponent(JSON.stringify(input))}`, body, { progress: (s, t) => o.onProgress?.(s, t), text: (t) => take(t, false) }, o.signal);
  } catch (e) {
    throw o.signal?.aborted ? localFault('cancelled') : localFault('offline', String(e));
  }
  try {
    take(r.text, true);
  } catch (e) {
    throw r.status >= 400 ? localFault('strange', `HTTP ${r.status}`) : toFault(e);
  }
  if (fault) throw new NovaFault({ status: r.status, ...fault });
  if (r.status >= 400) throw localFault('strange', `HTTP ${r.status}`);
  return last as Out;
}

/** Address of a download, also for <img src>. */
export const downloadUrl = (action: string, input: unknown): string => `/api/v1/down/${encodeURIComponent(action)}?input=${encodeURIComponent(JSON.stringify(input))}`;

/** Lets the browser save a file; it shows the progress itself. */
export function download(action: string, input: unknown): void {
  const a = document.createElement('a');
  a.href = downloadUrl(action, input);
  a.download = '';
  a.rel = 'noopener';
  document.body.append(a);
  a.click();
  a.remove();
}

/** Saves text that is already in the browser, for example a table. */
export function saveText(name: string, text: string | Blob, type = 'text/plain'): void {
  const url = URL.createObjectURL(new Blob([text], { type: `${type};charset=utf-8` }));
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

/** Puts text into the clipboard, also on plain http where the modern way is missing. */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    const old = document.activeElement as HTMLElement | null;
    const t = document.createElement('textarea');
    t.value = text;
    t.setAttribute('readonly', '');
    t.style.cssText = 'position:fixed;top:0;opacity:0';
    (old?.closest('[role="dialog"]') ?? document.body).append(t);
    t.select();
    const ok = document.execCommand('copy');
    t.remove();
    old?.focus();
    return ok;
  }
}
