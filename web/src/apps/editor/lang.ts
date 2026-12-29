/** Names of languages as Monaco calls them, by the name of a file. */
const byName: Record<string, string> = {
  dockerfile: 'dockerfile', containerfile: 'dockerfile', makefile: 'plaintext', caddyfile: 'nginx', 'nginx.conf': 'nginx', jenkinsfile: 'java', gemfile: 'ruby', rakefile: 'ruby',
  '.bashrc': 'shell', '.profile': 'shell', '.bash_profile': 'shell', '.bash_aliases': 'shell', '.zshrc': 'shell', '.zprofile': 'shell', '.editorconfig': 'ini', '.gitconfig': 'ini', '.npmrc': 'ini', fstab: 'ini',
};
const byEnd: Record<string, string> = {
  js: 'javascript', mjs: 'javascript', cjs: 'javascript', jsx: 'javascript', ts: 'typescript', mts: 'typescript', cts: 'typescript', tsx: 'typescript', json: 'json', jsonc: 'json', webmanifest: 'json', map: 'json',
  yml: 'yaml', yaml: 'yaml', html: 'html', htm: 'html', vue: 'html', svelte: 'html', css: 'css', scss: 'scss', less: 'less', md: 'markdown', markdown: 'markdown', py: 'python', go: 'go', rs: 'rust', php: 'php', rb: 'ruby',
  java: 'java', kt: 'kotlin', c: 'c', h: 'c', cpp: 'cpp', hpp: 'cpp', cc: 'cpp', cs: 'csharp', swift: 'swift', sh: 'shell', bash: 'shell', zsh: 'shell', sql: 'sql', xml: 'xml', svg: 'xml', plist: 'xml', lua: 'lua', pl: 'perl',
  ini: 'ini', conf: 'ini', cfg: 'ini', cnf: 'ini', toml: 'ini', properties: 'ini', env: 'ini', tf: 'hcl', hcl: 'hcl', graphql: 'graphql', proto: 'proto', dockerfile: 'dockerfile',
  service: 'ini', socket: 'ini', timer: 'ini', mount: 'ini', target: 'ini', path: 'ini', slice: 'ini', network: 'ini', netdev: 'ini', container: 'ini', volume: 'ini', desktop: 'ini',
};
export function languageOf(path: string, start = ''): string {
  const name = path.slice(path.lastIndexOf('/') + 1).toLowerCase();
  if (byName[name]) return byName[name];
  if (/\/nginx\//.test(path) && /(\.conf$|\/sites-|\/snippets\/|\/conf\.d\/)/.test(path)) return 'nginx';
  if (name === '.env' || name.startsWith('.env.')) return 'ini';
  const end = byEnd[name.slice(name.lastIndexOf('.') + 1)];
  if (name.includes('.') && end) return end;
  const first = /^#!.*?\b(bash|sh|zsh|dash|ash|python|node|perl|ruby|php)[\d.]*\b/.exec(start.slice(0, 200))?.[1];
  return first ? ({ python: 'python', node: 'javascript', perl: 'perl', ruby: 'ruby', php: 'php' }[first] ?? 'shell') : 'plaintext';
}
/** Proper names; they are the same in every language. */
export const languages: Record<string, string> = {
  c: 'C', cpp: 'C++', csharp: 'C#', css: 'CSS', dockerfile: 'Dockerfile', go: 'Go', graphql: 'GraphQL', hcl: 'HCL', html: 'HTML', ini: 'INI', java: 'Java', javascript: 'JavaScript', json: 'JSON', kotlin: 'Kotlin', less: 'Less', lua: 'Lua',
  markdown: 'Markdown', nginx: 'nginx', perl: 'Perl', php: 'PHP', proto: 'Protocol Buffers', python: 'Python', ruby: 'Ruby', rust: 'Rust', scss: 'SCSS', shell: 'Shell', sql: 'SQL', swift: 'Swift', typescript: 'TypeScript', xml: 'XML', yaml: 'YAML',
};
