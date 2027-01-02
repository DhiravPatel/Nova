import { dirname, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';
import hooks from 'eslint-plugin-react-hooks';
import ts from 'typescript-eslint';

const src = resolve(dirname(fileURLToPath(import.meta.url)), 'src');

/** Rules for applications that no published plugin has. */
const nova = {
  rules: {
    /** An application may use its own files, the three entrances and nothing of its neighbours. */
    'own-files': {
      meta: { type: 'problem', schema: [] },
      create(ctx) {
        const rel = relative(resolve(src, 'apps'), ctx.filename).split(sep);
        const own = resolve(src, 'apps', rel[0]);
        const test = /(\.test\.tsx?|[\\/]mock\.ts|\.fixture\.tsx?)$/.test(ctx.filename);
        const check = (node) => {
          const from = node.source?.value;
          if (typeof from !== 'string') return;
          if (from.startsWith('.')) {
            const to = resolve(dirname(ctx.filename), from);
            if (to !== own && !to.startsWith(own + sep)) ctx.report({ node, message: 'An application may only import its own files. Use openApp() or openObject() to reach another one.' });
          } else if (from.startsWith('@/')) {
            const ok = ['@/sdk', '@/ui', '@/i18n', '@/shared/terminal', '@/shared/git', '@/shared/names', '@/shared/code', '@/shared/releases', '@/shared/network', ...(test ? ['@/testing', '@/mock'] : [])];
            if (!ok.includes(from)) ctx.report({ node, message: `Applications use only ${ok.join(', ')}.` });
          } else if (/^(@radix-ui\/|radix-ui|@tanstack\/)/.test(from)) ctx.report({ node, message: 'Take the building block from @/ui, or add the missing one there.' });
        };
        return { ImportDeclaration: check, ExportNamedDeclaration: check, ExportAllDeclaration: check, ImportExpression: check };
      },
    },
    /** Visible text comes from language files. */
    'no-text': {
      meta: { type: 'problem', schema: [] },
      create(ctx) {
        const names = new Set(['label', 'title', 'placeholder', 'alt', 'aria-label', 'description', 'hint', 'summary', 'submit', 'verb', 'keep', 'body']);
        const words = (s) => /\p{L}{2,}/u.test(s);
        const message = 'Visible text belongs into en.json; use t(\'…\').';
        return {
          JSXText(node) {
            if (words(node.value)) ctx.report({ node, message });
          },
          JSXAttribute(node) {
            if (names.has(node.name.name) && node.value?.type === 'Literal' && words(String(node.value.value))) ctx.report({ node, message });
          },
        };
      },
    },
  },
};

const never = [
  { selector: "JSXAttribute[name.name='dangerouslySetInnerHTML']", message: 'Text of the server is shown as text. HTML is never inserted.' },
  { selector: "Property[key.name='dangerouslySetInnerHTML'], Property[key.value='dangerouslySetInnerHTML']", message: 'Text of the server is shown as text. HTML is never inserted.' },
  { selector: "AssignmentExpression[left.property.name=/^(innerHTML|outerHTML)$/]", message: 'HTML is never inserted. Use elements or textContent.' },
  { selector: "CallExpression[callee.property.name=/^(insertAdjacentHTML|write|writeln)$/][callee.object.name=/^(document|el|element|node)$/]", message: 'HTML is never inserted.' },
];
const building = [
  { selector: "JSXOpeningElement[name.name=/^(button|input|select|textarea|table|dialog)$/]", message: 'Use the building block from @/ui, or add the missing one there.' },
];

export default ts.config(
  { ignores: ['dist', 'dist-mock', 'node_modules', 'test-results', 'playwright-report'] },
  ...ts.configs.recommended,
  hooks.configs.flat.recommended,
  {
    files: ['**/*.{ts,tsx}'],
    rules: {
      'no-eval': 'error', 'no-implied-eval': 'error', 'no-new-func': 'error', 'no-script-url': 'error', eqeqeq: ['error', 'smart'],
      'no-restricted-syntax': ['error', ...never],
      '@typescript-eslint/no-unused-vars': ['error', { argsIgnorePattern: '^_', varsIgnorePattern: '^_' }],
      '@typescript-eslint/no-unused-expressions': 'off',
      // These two forbid the "latest value in a ref" pattern that the library relies on.
      'react-hooks/refs': 'off', 'react-hooks/set-state-in-effect': 'off', 'react-hooks/immutability': 'off', 'react-hooks/purity': 'off', 'react-hooks/preserve-manual-memoization': 'off', 'react-hooks/use-memo': 'off', 'react-hooks/incompatible-library': 'off',
    },
  },
  { files: ['src/apps/**/*.{ts,tsx}'], plugins: { nova }, rules: { 'nova/own-files': 'error', 'nova/no-text': 'error', 'no-restricted-syntax': ['error', ...never, ...building] } },
  { files: ['src/shared/**/*.tsx'], plugins: { nova }, rules: { 'nova/no-text': 'error' } },
  { files: ['src/apps/**/*.test.{ts,tsx}'], rules: { 'nova/no-text': 'off', 'no-restricted-syntax': ['error', ...never] } },
  { files: ['src/mock/apps/**/*.tsx'], ignores: ['**/*.test.tsx'], plugins: { nova }, rules: { 'nova/no-text': 'error', 'no-restricted-syntax': ['error', ...never, ...building] } },
);
