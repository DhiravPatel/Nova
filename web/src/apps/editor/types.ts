/** Shapes of the server; see docs/api-terminal-editor.md. */
export interface Form {
  encoding: string;
  bom?: boolean;
  lineEnds?: '' | 'lf' | 'crlf' | 'cr' | 'mixed';
}
export interface Style {
  indentWith?: 'tab' | 'space';
  indentSize?: number;
  tabWidth?: number;
  trimSpaces?: boolean;
  finalLine?: boolean;
}
export interface FileInfo extends Form {
  path: string;
  target?: string;
  size: number;
  version: string;
  modifiedAt: string;
  mode: string;
  owner: string;
  writable: boolean;
  sure: boolean;
  exact: boolean;
  style?: Style;
  viewer?: boolean;
  text?: string;
}
export interface Saved {
  path: string;
  version: string;
  size: number;
  modifiedAt: string;
  created?: boolean;
  same?: boolean;
  copy?: string;
  lineEnds?: Form['lineEnds'];
}
export interface ServerDraft extends Form {
  id: string;
  path: string;
  base: string;
  size: number;
  rev: number;
  updatedAt: string;
  discardedAt?: string;
}
export interface EditorPrefs {
  automaticSaving: 'off' | 'after-pause' | 'when-leaving';
  tidy: 'on' | 'off' | 'project';
  largest: number;
}
export interface Entry {
  name: string;
  folder?: boolean;
  link?: boolean;
  heavy?: boolean;
  special?: boolean;
}

/** A name as people see it. Bytes that are no text travel as U+0000 and two digits. */
export const shown = (name: string): string => name.replace(/\u0000[0-9a-f]{2}/g, '\ufffd').replace(/[\u0001-\u001f\u007f-\u009f\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, '\ufffd');
export const baseName = (p: string): string => shown(p.split('/').filter(Boolean).at(-1) ?? '/');
export const folderOf = (p: string): string => p.slice(0, p.lastIndexOf('/')) || '/';
export const join = (dir: string, name: string): string => (dir === '/' ? `/${name}` : `${dir}/${name}`);
