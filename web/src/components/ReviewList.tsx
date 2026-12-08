import { useState } from 'react';
import api, { errorMessage, isUnauthorized } from '../api';
import { branchText } from '../format';
import { settle, usePolling } from '../hooks/usePolling';
import type { Navigate } from '../App';
import type { Summary } from '../types';

const stateLabel: Record<Summary['state'], string> = {
  open: 'open',
  disconnected: 'client disconnected',
  finished: 'finished',
  aborted: 'discarded',
};

export default function ReviewList({ navigate }: { navigate: Navigate }) {
  const [reviews, setReviews] = useState<Summary[] | null>(null);
  const [error, setError] = useState<string | null>(null);

  usePolling(
    (isCurrent) =>
      settle(
        () => api.listReviews(),
        isCurrent,
        (data) => {
          setReviews(data);
          setError(null);
        },
        (err) => {
          setError(errorMessage(err));
          if (isUnauthorized(err)) navigate('/login');
        },
      ),
    5000,
    [navigate],
  );

  return (
    <div className="mx-auto min-h-screen max-w-5xl px-6 py-8">
      <h1 className="mb-4 text-sm font-semibold text-slate-900 dark:text-slate-100">llmvet reviews</h1>
      {error && (
        <p className="mb-4 text-sm text-red-600 dark:text-red-400">Error: {error}</p>
      )}
      <table className="w-full text-left text-xs">
        <thead>
          <tr className="border-b border-slate-200 text-slate-500 dark:border-slate-700 dark:text-slate-400">
            <th className="py-2 pr-4 font-medium">Repository</th>
            <th className="py-2 pr-4 font-medium">Scope</th>
            <th className="py-2 pr-4 font-medium">Credential</th>
            <th className="py-2 pr-4 font-medium">State</th>
            <th className="py-2 font-medium">Comments</th>
          </tr>
        </thead>
        <tbody>
          {(reviews ?? []).map((r) => (
            <tr key={r.id} className="border-b border-slate-100 dark:border-slate-800">
              <td className="py-2 pr-4">
                <a
                  href={`/r/${r.id}`}
                  onClick={(e) => {
                    e.preventDefault();
                    navigate(`/r/${r.id}`);
                  }}
                  className="font-medium text-blue-600 hover:underline dark:text-blue-400"
                >
                  {r.title || r.repo.name}
                </a>
                <span className="ml-2 text-slate-500 dark:text-slate-400">{branchText(r)}</span>
                {r.demo && <span className="ml-2 rounded bg-slate-100 px-1 dark:bg-slate-800">demo</span>}
              </td>
              <td className="py-2 pr-4 font-mono">{r.scope.requested || '—'}</td>
              <td className="py-2 pr-4">
                {r.credential}
                <span
                  className={`ml-1 rounded px-1 ${
                    r.trusted ? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900/60' : 'bg-amber-100 text-amber-800 dark:bg-amber-900/60'
                  }`}
                >
                  {r.trusted ? 'trusted' : 'untrusted'}
                </span>
              </td>
              <td className="py-2 pr-4">{stateLabel[r.state]}</td>
              <td className="py-2 tabular-nums">{r.comments}</td>
            </tr>
          ))}
          {reviews && reviews.length === 0 && (
            <tr>
              <td colSpan={5} className="py-8 text-center text-slate-500 dark:text-slate-400">
                No reviews yet.
              </td>
            </tr>
          )}
          {!reviews && !error && (
            <tr>
              <td colSpan={5} className="py-8 text-center text-slate-500 dark:text-slate-400">
                Loading…
              </td>
            </tr>
          )}
        </tbody>
      </table>
    </div>
  );
}
