import type { Fault, Job } from '@/sdk';

export const KINDS = ['text', 'number', 'choice', 'file', 'folder', 'project', 'container', 'service', 'secret'] as const;
export const RISKS = ['View', 'Change', 'Disrupt', 'Destroy', 'Critical'] as const;
export type Kind = (typeof KINDS)[number];
export type Risk = (typeof RISKS)[number];
export type Place = 'current' | 'new' | 'background';
export interface Blank { name: string; kind: Kind; label?: string; default?: string; options?: string[] }
export interface Body { purpose: string; command: string; blanks: Blank[]; risk?: Risk; system?: string }
export interface Snippet extends Body {
  id: string; name: string; visible: 'me' | 'project' | 'team'; project?: string; mine: boolean; by: string; why: string[]; risk: Risk; released: boolean;
  elsewhere?: boolean; origin?: string; version: number; at: string; used?: string; kept: string[];
}
export interface Listing { snippets: Snippet[]; hidden: number; system: string; label: string; most: number; terminal: boolean; release: boolean }
export interface Filled { line: string; special: string[]; quotes: string[] }
export interface FillOut { snippet: Snippet; values: Record<string, string>; filled?: Filled; error?: Fault; notice?: Fault; mark?: string; secrets: string[]; places: Place[]; place: Place | ''; production: boolean }
export interface RunOut { run: string; shell?: string; job?: Job; result: boolean }
export interface Run { id: string; snippet: string; name: string; place: Place; at: string; state: 'running' | 'good' | 'failed' | 'stopped' | 'unknown'; code: number; ms: number }
export interface Suggestion { name: string; command: string; blanks: Blank[]; risk: Risk; why: string[]; secret: boolean; similar: { id: string; name: string }[] }
/** The names of the blanks in a command, each once. */
export const placesOf = (command: string): string[] => [...new Set([...command.matchAll(/\{\{([a-z][a-z0-9_]{0,29})\}\}/g)].map((m) => m[1]!))];
