import { Eraser, ImageDown, Trash2, Undo2 } from 'lucide-react';
import { useCallback, useEffect, useRef, useState, type KeyboardEvent, type PointerEvent } from 'react';
import { useT } from '@/i18n';
import { announce, saveText } from '@/sdk';
import { Button, Notice } from '@/ui';

export interface Area { x: number; y: number; w: number; h: number }
/** Between two points, whichever way it was drawn, and never outside of the picture. */
export function between(a: { x: number; y: number }, b: { x: number; y: number }, size: { w: number; h: number }): Area {
  const fit = (v: number, most: number) => Math.round(Math.max(0, Math.min(most, v)));
  const [x1, x2] = [fit(Math.min(a.x, b.x), size.w), fit(Math.max(a.x, b.x), size.w)];
  const [y1, y2] = [fit(Math.min(a.y, b.y), size.h), fit(Math.max(a.y, b.y), size.h)];
  return { x: x1, y: y1, w: x2 - x1, h: y2 - y1 };
}
const most = 4000;

/**
 * A picture for a report. It never leaves this browser: covering happens here,
 * and the saved file is painted anew, so that nothing is left below a covered
 * part and no data of the camera or the program stays inside (HLP-08).
 */
export function Picture({ file, onRemove }: { file: File; onRemove: () => void }) {
  const t = useT('hlp');
  const canvas = useRef<HTMLCanvasElement>(null);
  const [image, setImage] = useState<ImageBitmap | null>(null);
  const [bad, setBad] = useState(false);
  const [areas, setAreas] = useState<Area[]>([]);
  const [frame, setFrame] = useState<Area | null>(null);
  const from = useRef<{ x: number; y: number } | null>(null);
  useEffect(() => {
    let gone = false;
    let mine: ImageBitmap | undefined;
    createImageBitmap(file).then((b) => { mine = b; if (gone) b.close(); else setImage(b); }, () => setBad(true));
    return () => { gone = true; mine?.close(); };
  }, [file]);
  const scale = image ? Math.min(1, most / Math.max(image.width, image.height)) : 1;
  const size = { w: Math.round((image?.width ?? 0) * scale), h: Math.round((image?.height ?? 0) * scale) };
  const paint = useCallback((withFrame: boolean) => {
    const g = canvas.current?.getContext('2d');
    if (!g || !image) return;
    g.drawImage(image, 0, 0, size.w, size.h);
    g.fillStyle = '#000';
    for (const a of areas) g.fillRect(a.x, a.y, a.w, a.h);
    if (!withFrame || !frame) return;
    g.lineWidth = Math.max(2, size.w / 400);
    g.strokeStyle = '#fff';
    g.strokeRect(frame.x, frame.y, frame.w, frame.h);
    g.setLineDash([8, 8]);
    g.strokeStyle = '#000';
    g.strokeRect(frame.x, frame.y, frame.w, frame.h);
    g.setLineDash([]);
  }, [image, areas, frame, size.w, size.h]);
  useEffect(() => paint(true), [paint]);

  const point = (e: PointerEvent) => {
    const r = canvas.current!.getBoundingClientRect();
    return { x: ((e.clientX - r.left) / r.width) * size.w, y: ((e.clientY - r.top) / r.height) * size.h };
  };
  const cover = (a: Area) => {
    if (a.w < 3 || a.h < 3) return;
    setAreas((l) => [...l, a]);
    announce(t('picture.covered'));
  };
  const keys = (e: KeyboardEvent) => {
    const step = Math.max(4, Math.round(size.w / 50));
    const d = { ArrowLeft: [-step, 0], ArrowRight: [step, 0], ArrowUp: [0, -step], ArrowDown: [0, step] }[e.key];
    const f = frame ?? { x: 0, y: 0, w: Math.round(size.w / 4), h: Math.round(size.h / 10) };
    if (d) setFrame(e.shiftKey ? { ...f, w: Math.max(step, Math.min(size.w - f.x, f.w + d[0]!)), h: Math.max(step, Math.min(size.h - f.y, f.h + d[1]!)) } : { ...f, x: Math.max(0, Math.min(size.w - f.w, f.x + d[0]!)), y: Math.max(0, Math.min(size.h - f.h, f.y + d[1]!)) });
    else if (e.key === 'Enter' && frame) cover(frame);
    else return;
    e.preventDefault();
  };
  const save = () => {
    paint(false);
    canvas.current!.toBlob((b) => { if (b) saveText('nova-report.png', b, 'image/png'); paint(true); }, 'image/png');
  };
  if (bad) return <Notice tone="danger" title={t('picture.bad')} action={{ label: t('picture.remove'), run: onRemove }} />;
  return (
    <section aria-label={t('picture.title')} className="flex flex-col gap-2">
      <p className="text-small text-soft">{t('picture.hint')}</p>
      <canvas ref={canvas} width={size.w} height={size.h} tabIndex={0} role="application" aria-label={t('picture.label')} className="max-h-96 max-w-full touch-none self-start border border-line object-contain"
        onKeyDown={keys}
        onPointerDown={(e) => { e.currentTarget.setPointerCapture(e.pointerId); from.current = point(e); setFrame(null); }}
        onPointerMove={(e) => { if (from.current) setFrame(between(from.current, point(e), size)); }}
        onPointerUp={(e) => { if (from.current) cover(between(from.current, point(e), size)); from.current = null; setFrame(null); }}
        onPointerCancel={() => { from.current = null; setFrame(null); }} />
      <div className="flex flex-wrap gap-2">
        {frame && <Button small icon={Eraser} onClick={() => cover(frame)}>{t('picture.cover')}</Button>}
        {areas.length > 0 && <Button small icon={Undo2} onClick={() => setAreas((l) => l.slice(0, -1))}>{t('picture.undo')}</Button>}
        {image && <Button small icon={ImageDown} onClick={save}>{t('picture.save')}</Button>}
        <Button small icon={Trash2} onClick={onRemove}>{t('picture.remove')}</Button>
      </div>
    </section>
  );
}
