export const maxPicture = 5 * 1024 * 1024;
export const pictureKinds = ['image/png', 'image/jpeg', 'image/webp'];

/** A copy that fits (DSK-10-E1): large enough for a screen, made here and not on the server. */
export async function smaller(file: Blob): Promise<Blob> {
  const image = await createImageBitmap(file);
  try {
    for (const [side, quality] of [[3840, 0.85], [2560, 0.8], [1920, 0.7]] as const) {
      const share = Math.min(1, side / Math.max(image.width, image.height));
      const canvas = document.createElement('canvas');
      canvas.width = Math.max(1, Math.round(image.width * share));
      canvas.height = Math.max(1, Math.round(image.height * share));
      canvas.getContext('2d')!.drawImage(image, 0, 0, canvas.width, canvas.height);
      const out = await new Promise<Blob | null>((done) => canvas.toBlob(done, 'image/jpeg', quality));
      if (out && out.size <= maxPicture) return out;
    }
  } finally {
    image.close();
  }
  throw new Error('the picture does not become small enough');
}
