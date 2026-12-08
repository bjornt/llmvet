import type { Comment, CommentInput, Decision, DecisionKind, Stack, Summary, ViewDiff } from './types';

// ApiError carries the status and the `error` text of a failed API request.
export class ApiError extends Error {
  status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

export function isUnauthorized(err: unknown): boolean {
  return err instanceof ApiError && err.status === 401;
}

async function send(path: string, init: RequestInit = {}): Promise<Response> {
  const res = await fetch(path, init);
  // A 304 answers a conditional request: the one it names is still current.
  if (res.ok || res.status === 304) return res;
  const body = await res.json().catch(() => undefined);
  throw new ApiError(res.status, typeof body?.error === 'string' ? body.error : `request failed (${res.status})`);
}

function json(method: string, body: unknown): RequestInit {
  return {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  };
}

async function readJson<T>(path: string, init: RequestInit = {}): Promise<T> {
  const res = await send(path, init);
  return res.status === 204 ? (undefined as T) : res.json();
}

const reviews = '/api/reviews';

export default {
  session: () => readJson<{ ok: boolean }>('/api/session'),

  login: (code: string) => readJson<undefined>('/api/login', json('POST', { code })),

  listReviews: () => readJson<Summary[]>(reviews),

  review: (id: string) => readJson<Summary>(`${reviews}/${id}`),

  stack: (id: string) => readJson<Stack>(`${reviews}/${id}/stack`),

  // view returns null for the diff on a 304: the one named by etag is still current.
  view: async (id: string, view: string, etag?: string): Promise<{ diff: ViewDiff | null; etag: string }> => {
    const res = await send(`${reviews}/${id}/view?v=${encodeURIComponent(view)}`, {
      headers: etag ? { 'If-None-Match': etag } : {},
    });
    return { diff: res.status === 304 ? null : await res.json(), etag: res.headers.get('ETag') ?? etag ?? '' };
  },

  comments: (id: string) => readJson<Comment[]>(`${reviews}/${id}/comments`),

  createComment: (id: string, input: CommentInput) => readJson<Comment>(`${reviews}/${id}/comments`, json('POST', input)),

  editComment: (id: string, cid: string, body: string) =>
    readJson<Comment>(`${reviews}/${id}/comments/${cid}`, json('PATCH', { body })),

  deleteComment: (id: string, cid: string) => readJson<undefined>(`${reviews}/${id}/comments/${cid}`, { method: 'DELETE' }),

  prompt: (id: string, decision: 'submit' | 'approve') =>
    readJson<{ text: string }>(`${reviews}/${id}/prompt?decision=${decision}`),

  finish: (id: string, decision: DecisionKind) =>
    readJson<Decision>(`${reviews}/${id}/finish`, json('POST', { decision })),
};
