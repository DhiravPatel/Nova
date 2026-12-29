export const dynamic = 'force-dynamic';

/** Answers as long as the application can do its work. */
export function GET() {
  return Response.json({ status: 'ok' });
}
