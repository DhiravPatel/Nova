import type { Fault } from '@/sdk';

export const kinds = ['projects', 'websites', 'containers', 'databases', 'services', 'schedules'] as const;
export type Kind = (typeof kinds)[number];
export const places = ['home', 'web', 'folders'] as const;
export type Place = (typeof places)[number];

export interface Sign { says: string; name?: string; file?: string; port?: number; doubt?: boolean }
export interface Item {
  key: string; kind: Kind; name: string; place: string; about?: string; account?: string; running: boolean; ports: number[];
  certainty: 'sure' | 'likely' | 'unsure'; evidence: Sign[]; with: string[]; project?: { id: string; name: string }; adopted: boolean; ignored: boolean;
}
export interface View {
  seq: number; done: boolean; partial: boolean; folders: number;
  late?: Fault; unclear?: Fault; unread: { file: string; line?: number }[];
  double?: Fault; clashes: { port: number; claims: { kind: string; name: string; running: boolean }[] }[];
  missing: { kind: string; why: Fault }[]; items: Item[];
}
export interface Choices { where: Place[]; folders?: string[]; kinds: Kind[] }
