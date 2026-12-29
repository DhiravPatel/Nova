/*
 * A name from the server is a string in which every byte without a meaning is
 * written as U+0000 and two hexadecimal digits. It goes back exactly as it
 * came; only what these functions return is shown.
 */
const wrong = /\0[0-9a-f]{2}/g;
const invisible = /[\u0080-\u009f\u2028\u2029\ufffd]|(?![\u200c\u200d])\p{Cf}/gu;

/** A name as text that is safe to show: line breaks and marks that change the direction become signs. */
export const display = (name: string): string =>
  name.replace(wrong, '\ufffd').replace(/[\u0000-\u001f]/g, (c) => String.fromCharCode(0x2400 + c.charCodeAt(0))).replace(/\u007f/g, '\u2421').replace(invisible, '\ufffd');

/** The same for a line of a file, where a tab is usual and stays. */
export const displayLine = (line: string): string => line.split('\t').map(display).join('\t');

export const baseName = (path: string): string => path.slice(path.lastIndexOf('/') + 1) || '/';
export const folderOf = (path: string): string => (path.includes('/') ? path.slice(0, path.lastIndexOf('/')) : '');
