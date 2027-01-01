import { File, FileArchive, FileImage, FileText, Folder, FolderSymlink, Link2, type LucideIcon } from 'lucide-react';
import { ending } from './names.ts';
import type { Entry } from './types.ts';

export const pictures = /^\.(png|jpe?g|gif|webp|avif|bmp|ico)$/;
export const archives = /^\.(zip|tar|tgz|tbz2|txz|tzst|gz|xz|bz2|zst|tar\.\w+)$/;
const texts = /^\.(txt|md|log|csv|json|ya?ml|toml|ini|conf|cfg|env|sh|py|js|ts|tsx|jsx|go|rs|php|rb|java|c|h|cpp|css|html?|xml|sql)$/;

export function iconOf(e: Pick<Entry, 'name' | 'kind' | 'targetKind'>): LucideIcon {
  if (e.kind === 'link') return e.targetKind === 'folder' ? FolderSymlink : Link2;
  if (e.kind === 'folder') return Folder;
  const x = ending(e.name);
  return pictures.test(x) ? FileImage : archives.test(x) ? FileArchive : texts.test(x) ? FileText : File;
}
