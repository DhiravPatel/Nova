import type { Finding, Ref } from '../types.ts';

/* What internal/modules/ctr/stacks.go and internal/broker/api/stacks.go answer. */
export interface File { name: string; text: string }
export interface Stack {
  engine: string; name: string; title?: string; project?: string; owner?: string; version: number; at?: string; by?: string; folder?: string; files: string[]; services: string[]; running: number; all: number;
}
export interface Version { n: number; files?: File[]; profiles: string[]; values: Record<string, string>; print: string; result: Record<string, string>; at: string; by: string }
export interface StackDetail extends Stack { env?: string; current: Version; versions: Version[]; secrets: string[] }
export interface Issue { file: string; line: number; column?: number; code: string; message: string; next?: string; service?: string; word?: string; suggest?: string; hint?: boolean }
export interface Variable { name: string; file: string; line: number; missing?: boolean; needed?: boolean; secret?: boolean; hint?: string }
export type PartAction = 'keep' | 'start' | 'create' | 'settings' | 'image' | 'again' | 'remove' | 'orphan';
export interface Part {
  service: string; action: PartAction; changed: string[]; byHand?: boolean; how?: string; foreign?: boolean; container?: Ref; running?: boolean; state?: string; image?: string; fetch?: boolean; build?: boolean; findings: Finding[]; keeps?: string[];
}
export interface StackPlan { parts: Part[]; networks: string[]; volumes: string[]; verdict?: '' | 'asks' | 'refused'; critical?: boolean; mark: string; taken: string[]; adopt?: boolean }
export interface Checked { name: string; issues: Issue[]; variables: Variable[]; profiles: string[]; services: string[]; plan?: StackPlan; print: string }
export interface PartDone { service: string; action: string; container?: Ref; state: string; code?: string; exit?: number; detail?: string }
export interface How { all?: boolean; orphans?: boolean; pull?: boolean; adopt?: boolean; byHand?: boolean; write?: boolean; reason?: string; mark?: string; from?: number }
export interface Wish extends How {
  engine: string; name: string; project?: string; env?: string; title?: string; folder?: string; files: File[]; profiles?: string[]; values?: Record<string, string>; secrets?: Record<string, string>; base: number;
}
/** Compose files of a project. `more` are others in the same folder, which Compose takes only when told. */
export interface FromProject { folders: { folder: string; files: File[]; more: string[] }[]; repository: boolean; writable: boolean }
export interface Applied { version: number; written?: string[]; repository?: boolean }

/** What is sent for a stack as it was last carried out. */
export const again = (d: StackDetail): Wish => ({ engine: d.engine, name: d.name, project: d.project, env: d.env, title: d.title, ...(d.project && d.folder && { folder: d.folder }), files: d.current.files ?? [], profiles: d.current.profiles, base: d.version });
