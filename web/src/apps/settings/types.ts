export type Value = string | number | boolean | null;
export interface Setting {
  key: string;
  module: string;
  name: string;
  meaning: string;
  kind: 'int' | 'bool' | 'text' | 'choice';
  default: Value;
  value?: Value;
  changed: boolean;
  /** The value may only be seen by people who may change it. */
  hidden?: boolean;
  min?: number;
  max?: number;
  unit?: string;
  options?: string[];
  personal: boolean;
  mayChange: boolean;
  /** Changed without a typed confirmation. */
  light: boolean;
  by?: string;
  at?: string;
}
export interface SetIn {
  key: string;
  value: Value;
  expect?: Value;
  reason?: string;
}
export interface SetOut {
  /** null is the starting value. */
  before: Value;
  value: Value;
}
export interface Change {
  id: number;
  at: string;
  by: string;
  byName: string;
  key: string;
  name: string;
  known: boolean;
  old?: Value;
  new?: Value;
  reason?: string;
  /** Changed together with others. */
  batch?: string;
}
export interface History {
  changes: Change[];
  next?: number;
}
export interface Memory {
  mode: 'automatic' | 'on' | 'off';
  low: boolean;
  below: number;
  total?: number;
  available?: number;
  own: number;
  suggest?: string;
  short?: { code: string; message: string; next?: string };
  decisions: { id: string; normal: number; low: number; unit: string }[];
}
export interface Copy {
  name: string;
  at: string;
  why: string;
  size: number;
}
export interface Records {
  copies: Copy[];
  keepDays: number;
  bytes: number;
  folder: string;
  next: string;
  failed?: { at: string; error: { code: string; message: string; next?: string } };
  restored?: { at: string; copy: string; copyAt?: string };
}
export interface Report {
  sound: boolean;
  problem?: string;
  chainOK: boolean;
  entries: number;
  keyFits: boolean;
  keyKnown: boolean;
}
export interface Usage {
  choice: 'nothing' | 'anonymous-facts';
  content: string;
  bytes: number;
  sending: boolean;
  ask: boolean;
  added: string[];
  at?: string;
}
