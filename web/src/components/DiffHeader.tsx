import type { DecisionKind } from '../types';
import type { ViewOption } from '../format';

interface DiffHeaderProps {
  viewOptions: ViewOption[];
  view: string | undefined;
  onViewChange: (view: string) => void;
  viewType: 'unified' | 'split';
  fileCount: number;
  addCount: number;
  delCount: number;
  commentCount: number;
  hideUntracked: boolean;
  untrackedCount: number;
  busy: boolean;
  onViewTypeChange: (viewType: 'unified' | 'split') => void;
  onHideUntrackedChange: (hide: boolean) => void;
  onFinish: (kind: DecisionKind) => void;
}

const selectClass =
  'rounded border border-slate-300 bg-white px-2 py-1 text-xs text-slate-800 dark:border-slate-600 dark:bg-slate-900 dark:text-slate-100';
const outlineButtonClass =
  'rounded-md border border-slate-300 bg-white px-3 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-600 dark:bg-slate-800 dark:text-slate-300 dark:hover:bg-slate-700';

export default function DiffHeader({
  viewOptions,
  view,
  onViewChange,
  viewType,
  fileCount,
  addCount,
  delCount,
  commentCount,
  hideUntracked,
  untrackedCount,
  busy,
  onViewTypeChange,
  onHideUntrackedChange,
  onFinish,
}: DiffHeaderProps) {
  return (
    <header className="sticky top-0 z-10 border-b border-slate-200 bg-white/95 backdrop-blur dark:border-slate-700 dark:bg-slate-900/95">
      <div className="flex items-center justify-between gap-4 px-4 py-2">
        <div className="flex items-center gap-3">
          <h1 className="text-sm font-semibold text-slate-900 dark:text-slate-100">
            <a href="/" className="hover:underline">
              llmvet
            </a>
          </h1>
          <select
            aria-label="Diff view"
            value={view ?? ''}
            onChange={(e) => onViewChange(e.target.value)}
            disabled={viewOptions.length === 0}
            className={`${selectClass} max-w-xs`}
          >
            {viewOptions.length === 0 && <option value="">Loading…</option>}
            {viewOptions.map((o) => (
              <option key={o.value} value={o.value}>
                {o.label}
              </option>
            ))}
          </select>
          {untrackedCount > 0 && (
            <label className="flex cursor-pointer select-none items-center gap-1.5 text-xs text-slate-500 dark:text-slate-400">
              <input
                type="checkbox"
                checked={hideUntracked}
                onChange={(e) => onHideUntrackedChange(e.target.checked)}
                className="rounded border-slate-300 text-blue-500 focus:ring-blue-400 dark:border-slate-600"
              />
              hide untracked ({untrackedCount})
            </label>
          )}
        </div>

        <div className="flex items-center gap-4">
          <span className="text-xs text-slate-500 dark:text-slate-400">
            <span className="font-medium text-green-600 dark:text-green-400">+{addCount}</span>{' '}
            <span className="font-medium text-red-600 dark:text-red-400">-{delCount}</span>{' '}
            in {fileCount} file{fileCount !== 1 ? 's' : ''}
            {commentCount > 0 && (
              <>
                ,{' '}
                <span className="font-medium text-blue-600 dark:text-blue-400">
                  {commentCount} comment{commentCount !== 1 ? 's' : ''}
                </span>
              </>
            )}
          </span>

          <div className="flex items-center gap-2">
            <button
              onClick={() => onFinish('submit')}
              disabled={commentCount === 0 || busy}
              title={commentCount === 0 ? 'Add a comment to submit a review' : undefined}
              className="rounded-md bg-blue-600 px-3 py-1 text-xs font-medium text-white hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50"
            >
              Submit Review
            </button>
            <button onClick={() => onFinish('approve')} disabled={busy} className={outlineButtonClass}>
              {commentCount > 0 ? `Approve with ${commentCount} note${commentCount !== 1 ? 's' : ''}` : 'Approve'}
            </button>
            <button onClick={() => onFinish('discard')} disabled={busy} className={outlineButtonClass}>
              Discard review
            </button>
          </div>

          <div className="flex items-center gap-1 rounded-lg bg-slate-100 p-0.5 dark:bg-slate-800">
            {(['unified', 'split'] as const).map((name) => (
              <button
                key={name}
                onClick={() => onViewTypeChange(name)}
                className={`rounded-md px-2.5 py-1 text-xs font-medium capitalize transition-colors ${
                  viewType === name
                    ? 'bg-white text-slate-900 shadow-sm dark:bg-slate-700 dark:text-slate-100'
                    : 'text-slate-500 hover:text-slate-700 dark:text-slate-400 dark:hover:text-slate-200'
                }`}
              >
                {name}
              </button>
            ))}
          </div>
        </div>
      </div>
    </header>
  );
}
