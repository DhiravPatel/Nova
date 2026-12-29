/// <reference types="vite/client" />
declare module 'virtual:nova-app-texts' {
  const texts: Record<string, { module: string; texts: Record<string, unknown> }>;
  export default texts;
}
declare module '@fontsource-variable/*';
