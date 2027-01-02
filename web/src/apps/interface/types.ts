export interface Ending { version: string; after?: string; use?: string }
export interface Func {
  name: string; words: string; module: string; title: string; feature: string; permission: string; allows: string; risk: string;
  confirm: boolean; state: 'stable' | 'trial' | 'ending'; ends?: Ending; kind: 'wish' | 'down' | 'up'; may: boolean;
}
export interface Functions { functions: Func[]; gone: { name: string; ends: Ending }[]; interface: string; limit: number }
export interface Schema {
  $ref?: string; type?: string | string[]; format?: string; items?: Schema; properties?: Record<string, Schema>; required?: string[];
  additionalProperties?: Schema; anyOf?: Schema[];
}
export interface Detail extends Func {
  input: Schema; output: Schema; schemas: Record<string, Schema>;
  errors: { code: string; when: string; says: string; next: string }[];
  /** Kinds of objects behind fields that can be chosen from a list. */
  picks: Record<string, string>;
}
export interface Scope { kind: string; id?: string; env?: string; name?: string }
export interface Thing { kind: string; id: string; name?: string; project?: string; env?: string }
export interface Enough { rights: { permission: string; scope: Scope }[]; sentence: string; may: boolean; any: boolean; touches: Thing[]; confirm: boolean }
export interface Use { token: string; name: string; person: string; action: string; state: 'trial' | 'ending'; ends?: Ending; count: number; firstAt: string; lastAt: string }
