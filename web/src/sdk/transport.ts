/** What the live channel needs from a WebSocket. */
export interface SocketLike {
  binaryType: string;
  readonly readyState: number;
  send(data: string | ArrayBufferView<ArrayBuffer>): void;
  close(): void;
  onopen: ((e: never) => void) | null;
  onmessage: ((e: { data: unknown }) => void) | null;
  onclose: ((e: never) => void) | null;
  onerror: ((e: never) => void) | null;
}

export interface UploadHandle {
  /** Sends the body and calls back with the text that the server has sent so far. */
  (path: string, body: Blob, on: { progress(sent: number, total: number): void; text(soFar: string): void }, signal?: AbortSignal): Promise<{ status: number; text: string }>;
}

/** The only place that talks to the network. The mock replaces it. */
export interface Transport {
  fetch(path: string, init?: RequestInit): Promise<Response>;
  socket(path: string): SocketLike;
  upload: UploadHandle;
}

const browser: Transport = {
  fetch: (path, init) => fetch(path, { credentials: 'same-origin', cache: 'no-store', ...init }),
  socket: (path) => new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}${path}`) as unknown as SocketLike,
  // fetch() cannot report how much was sent, so uploads use the older interface.
  upload: (path, body, on, signal) =>
    new Promise((resolve, reject) => {
      const x = new XMLHttpRequest();
      x.open('POST', path);
      x.setRequestHeader('X-Nova', '1');
      x.setRequestHeader('Content-Type', 'application/octet-stream');
      x.upload.onprogress = (e) => on.progress(e.loaded, e.total);
      x.onprogress = () => on.text(x.responseText);
      x.onload = () => resolve({ status: x.status, text: x.responseText });
      x.onerror = () => reject(new TypeError('network'));
      x.onabort = () => reject(new DOMException('stopped', 'AbortError'));
      signal?.addEventListener('abort', () => x.abort(), { once: true });
      if (signal?.aborted) return reject(new DOMException('stopped', 'AbortError'));
      x.send(body);
    }),
};

let current = browser;
export const transport = (): Transport => current;
export const setTransport = (t: Transport | null): void => {
  current = t ?? browser;
};
