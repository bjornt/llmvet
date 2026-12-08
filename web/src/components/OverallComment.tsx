import { useState } from 'react';
import type { Comment } from '../types';

interface OverallCommentProps {
  comment: Comment | undefined;
  onSave: (body: string) => Promise<boolean>;
  onDelete: () => void;
}

// OverallComment is the review's overall comment, above the diff: the text
// box that starts or edits it, or the saved text.
export default function OverallComment({ comment, onSave, onDelete }: OverallCommentProps) {
  const [draft, setDraft] = useState<string | null>(null);

  const done = async () => {
    const body = draft?.trim();
    if (!body || !(await onSave(body))) return;
    setDraft(null);
  };

  return (
    <section className="border-b border-slate-200 px-4 py-2 text-xs dark:border-slate-700">
      <div className="mb-1 font-medium text-slate-600 dark:text-slate-300">Overall comment</div>
      {draft === null ? (
        comment && (
          <>
            <p className="max-w-[100ch] whitespace-pre-wrap text-slate-800 dark:text-slate-200">{comment.body}</p>
            <div className="mt-1 flex gap-2 text-slate-500 dark:text-slate-400">
              <button className="hover:text-slate-700 dark:hover:text-slate-200" onClick={() => setDraft(comment.body)}>
                Edit
              </button>
              <button className="hover:text-red-600 dark:hover:text-red-400" onClick={onDelete}>
                Delete
              </button>
            </div>
          </>
        )
      ) : (
        <>
          <textarea
            autoFocus
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Escape') setDraft(null);
              if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) void done();
            }}
            placeholder="Write a comment about the change as a whole…"
            rows={3}
            className="w-full max-w-[100ch] resize-y rounded border border-slate-300 bg-white px-2 py-1 text-xs text-slate-800 placeholder:text-slate-400 focus:border-blue-400 focus:outline-none focus:ring-1 focus:ring-blue-400 dark:border-slate-600 dark:bg-slate-900 dark:text-slate-200 dark:placeholder:text-slate-500 dark:focus:border-blue-500"
          />
          <div className="mt-1.5 flex items-center justify-between">
            <span className="text-[10px] text-slate-500 dark:text-slate-400">{draft.trim() ? 'Ctrl+Enter to save' : ''}</span>
            <div className="flex gap-1.5">
              <button
                onClick={() => setDraft(null)}
                className="rounded px-2 py-0.5 text-xs text-slate-500 hover:text-slate-700 dark:text-slate-400 dark:hover:text-slate-200"
              >
                Cancel
              </button>
              <button
                onClick={() => void done()}
                disabled={!draft.trim()}
                className="rounded bg-blue-600 px-2 py-0.5 text-xs text-white hover:bg-blue-700 disabled:cursor-not-allowed disabled:opacity-50"
              >
                Save
              </button>
            </div>
          </div>
        </>
      )}
      {draft === null && !comment && (
        <button
          onClick={() => setDraft('')}
          className="rounded border border-slate-300 px-2 py-0.5 text-xs text-slate-700 hover:bg-slate-50 dark:border-slate-600 dark:text-slate-300 dark:hover:bg-slate-700"
        >
          Add an overall comment
        </button>
      )}
    </section>
  );
}
