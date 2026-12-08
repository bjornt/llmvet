import { useRef, useMemo, useCallback, useState } from 'react';
import { addDelCounts } from '../transform';
import { useQueryParam } from '../hooks/useQueryParams';
import { branchText, sameView, viewOptions } from '../format';
import DiffHeader from './DiffHeader';
import FileList from './FileList';
import FileDiff from './FileDiff';
import OverallComment from './OverallComment';
import type { ComposerTarget, Comment, Decision, DecisionKind, Side, Stack, Summary, ViewDiff } from '../types';

interface DiffViewerProps {
  summary: Summary | null;
  stack: Stack | null;
  diff: ViewDiff | null;
  view: string | undefined;
  comments: Comment[];
  composer: ComposerTarget | null;
  onStartComposer: (target: ComposerTarget) => void;
  onCancelComposer: () => void;
  onSaveComment: (target: ComposerTarget, body: string) => Promise<boolean>;
  onSaveOverall: (body: string, editId?: string) => Promise<boolean>;
  onDeleteComment: (cid: string) => Promise<void>;
  onViewChange: (view: string) => void;
  previewKind: 'submit' | 'approve';
  onPreviewKindChange: (kind: 'submit' | 'approve') => void;
  previewText: string | null;
  busy: boolean;
  onFinish: (kind: DecisionKind) => void;
  decision: Decision | null;
  errors: string[];
}

const bannerClass = 'border-b px-4 py-1.5 text-xs';
const errorBanner = `${bannerClass} bg-red-50 text-red-700 dark:bg-red-950/50 dark:text-red-300`;
const warnBanner = `${bannerClass} bg-amber-50 text-amber-800 dark:bg-amber-950/50 dark:text-amber-300`;

function commentKey(path: string, side: Side, line: number): string {
  return `${path}|${side}|${line}`;
}

function EndScreen({ decision, commentCount }: { decision: Decision; commentCount: number }) {
  const [copied, setCopied] = useState(false);
  const title = {
    submit: 'Review submitted',
    approve: commentCount > 0 ? 'Approved with notes' : 'Approved',
    discard: 'Review discarded',
  }[decision.kind];

  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-4 p-6">
      <div className="text-lg font-semibold text-slate-900 dark:text-slate-100">{title}</div>
      {decision.text && (
        <>
          <pre className="max-h-[60vh] max-w-[100ch] overflow-auto whitespace-pre-wrap rounded border border-slate-200 bg-slate-50 p-3 text-left text-xs text-slate-800 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200">
            {decision.text}
          </pre>
          <button
            onClick={() => {
              navigator.clipboard.writeText(decision.text).then(
                () => setCopied(true),
                () => setCopied(false),
              );
            }}
            className="rounded-md border border-slate-300 bg-white px-3 py-1 text-xs font-medium text-slate-700 hover:bg-slate-50 dark:border-slate-600 dark:bg-slate-800"
          >
            {copied ? 'Copied' : 'Copy'}
          </button>
        </>
      )}
      <div className="text-sm text-slate-500 dark:text-slate-400">You can close this tab.</div>
    </div>
  );
}

export default function DiffViewer({
  summary,
  stack,
  diff,
  view,
  comments,
  composer,
  onStartComposer,
  onCancelComposer,
  onSaveComment,
  onSaveOverall,
  onDeleteComment,
  onViewChange,
  previewKind,
  onPreviewKindChange,
  previewText,
  busy,
  onFinish,
  decision,
  errors,
}: DiffViewerProps) {
  const [viewType, setViewType] = useQueryParam('view', 'unified');
  const [hideUntrackedStr, setHideUntracked] = useQueryParam('hide_untracked', 'false');
  const resolvedViewType = viewType === 'split' ? 'split' : 'unified';
  const hideUntracked = hideUntrackedStr === 'true';

  const files = diff?.files ?? [];
  const visibleFiles = useMemo(
    () => (hideUntracked ? files.filter((f) => !f.untracked) : files),
    [files, hideUntracked],
  );
  const untrackedCount = files.filter((f) => f.untracked).length;

  const fileRefs = useRef<Map<string, HTMLDivElement>>(new Map());
  const [activePath, setActivePath] = useQueryParam('file', '');

  // commentsByKey holds the comments made on this view, by the line they anchor.
  const { commentsByKey, lineKeys } = useMemo(() => {
    const byKey = new Map<string, Comment[]>();
    const lines = new Set<string>();
    for (const file of files) {
      for (const hunk of file.hunks) {
        for (const line of hunk.lines) {
          if (line.new !== null) lines.add(commentKey(file.path, 'new', line.new));
          if (line.old !== null) lines.add(commentKey(file.path, 'old', line.old));
        }
      }
    }
    for (const c of comments) {
      if (!c.view || !diff || !sameView(c.view, diff.view) || !c.path || !c.side || !c.start_line) continue;
      const key = commentKey(c.path, c.side, c.start_line);
      byKey.set(key, [...(byKey.get(key) ?? []), c]);
    }
    return { commentsByKey: byKey, lineKeys: lines };
  }, [comments, diff, files]);

  // Comments whose line is no longer part of the diff are listed below it.
  const unplaced = useMemo(
    () => [...commentsByKey].filter(([key]) => !lineKeys.has(key)).flatMap(([, list]) => list),
    [commentsByKey, lineKeys],
  );

  const { fileCount, addCount, delCount } = useMemo(() => {
    let adds = 0;
    let dels = 0;
    for (const file of visibleFiles) {
      const c = addDelCounts(file);
      adds += c.adds;
      dels += c.dels;
    }
    return { fileCount: visibleFiles.length, addCount: adds, delCount: dels };
  }, [visibleFiles]);

  const commentCountsByFile = useMemo(() => {
    const map: Record<string, number> = {};
    for (const c of comments) {
      if (c.path) map[c.path] = (map[c.path] || 0) + 1;
    }
    return map;
  }, [comments]);

  const overall = comments.find((c) => !c.view);

  const scrollToFile = useCallback(
    (path: string) => {
      fileRefs.current.get(path)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
      setActivePath(path);
    },
    [setActivePath],
  );

  const setFileRef = useCallback((path: string, el: HTMLDivElement | null) => {
    if (el) fileRefs.current.set(path, el);
    else fileRefs.current.delete(path);
  }, []);

  if (decision) {
    return <EndScreen decision={decision} commentCount={comments.length} />;
  }

  const warnings = [
    ...(diff?.stale
      ? ['This view was loaded before the client disconnected and may be out of date.']
      : []),
    ...(stack?.stale
      ? ['The stack was loaded before the client disconnected and may be out of date.']
      : []),
    ...(stack?.warnings ?? []),
    ...(diff?.warnings ?? []),
    ...(diff?.truncated ? ['The file list was cut short: not every changed file is shown.'] : []),
  ];
  const scope = [summary?.repo.toplevel, summary?.scope.requested || (summary ? '—' : '')].filter(Boolean).join(' · ');

  return (
    <div className="flex min-h-screen flex-col">
      <DiffHeader
        viewOptions={viewOptions(stack)}
        view={view}
        onViewChange={onViewChange}
        viewType={resolvedViewType}
        fileCount={fileCount}
        addCount={addCount}
        delCount={delCount}
        commentCount={comments.length}
        hideUntracked={hideUntracked}
        untrackedCount={untrackedCount}
        busy={busy}
        onViewTypeChange={setViewType}
        onHideUntrackedChange={(v) => setHideUntracked(String(v))}
        onFinish={onFinish}
      />

      {summary && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-slate-200 px-4 py-1.5 text-xs text-slate-600 dark:border-slate-700 dark:text-slate-300">
          <span className="font-medium">{summary.title || summary.repo.name}</span>
          <span className="font-mono">{summary.repo.name}</span>
          <span className="font-mono">{scope}</span>
          {branchText(summary) && (
            <span>
              on <span className="font-mono">{branchText(summary)}</span>
            </span>
          )}
          <span>{summary.state === 'open' ? 'client connected' : 'client disconnected'}</span>
          <span>
            {summary.credential}
            <span
              className={`ml-1 rounded px-1 ${
                summary.trusted
                  ? 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900/60'
                  : 'bg-amber-100 text-amber-800 dark:bg-amber-900/60'
              }`}
            >
              {summary.trusted ? 'trusted' : 'untrusted'}
            </span>
          </span>
          {summary.demo && <span className="rounded bg-slate-100 px-1 dark:bg-slate-800">demo</span>}
        </div>
      )}

      {errors.map((message) => (
        <div key={message} className={errorBanner} role="alert">
          {message}
        </div>
      ))}
      {summary?.state === 'disconnected' && (
        <div className={warnBanner}>
          The client is disconnected: the diff is the last one it sent, and comments can still be written.
        </div>
      )}
      {warnings.map((message) => (
        <div key={message} className={warnBanner}>
          {message}
        </div>
      ))}

      <OverallComment
        comment={overall}
        onSave={onSaveOverall}
        onDelete={() => void onDeleteComment(overall!.id)}
      />

      <div className="flex flex-1">
        <FileList files={visibleFiles} activePath={activePath || null} onFileClick={scrollToFile} commentCounts={commentCountsByFile} />
        <main className="flex-1">
          {diff?.too_large && <div className="px-4 py-8 text-center text-sm text-slate-500 dark:text-slate-400">This diff is too large to show.</div>}
          {diff && !diff.too_large && visibleFiles.length === 0 && (
            <div className="px-4 py-8 text-center text-sm text-slate-500 dark:text-slate-400">No changes detected</div>
          )}
          {!diff && <div className="px-4 py-8 text-center text-sm text-slate-500 dark:text-slate-400">Loading diff…</div>}
          {visibleFiles.map((file) => (
            <div
              key={file.path}
              ref={(el) => setFileRef(file.path, el)}
              className="border-b border-slate-200 dark:border-slate-700"
            >
              <div className="sticky top-10 z-10 bg-slate-50 px-4 py-1.5 text-xs font-medium text-slate-600 dark:bg-slate-800 dark:text-slate-300">
                <span className="font-mono">{file.path}</span>
              </div>
              <FileDiff
                file={file}
                viewType={resolvedViewType}
                commentsByKey={commentsByKey}
                composer={composer}
                onStartComposer={onStartComposer}
                onSaveComment={onSaveComment}
                onDeleteComment={onDeleteComment}
                onCancelComposer={onCancelComposer}
              />
            </div>
          ))}
          {unplaced.length > 0 && (
            <section className="px-4 py-4 text-xs">
              <div className="mb-1 font-medium text-slate-600 dark:text-slate-300">Comments on lines no longer in this diff</div>
              {unplaced.map((c) => (
                <div key={c.id} className="mb-1 max-w-[100ch] rounded border border-slate-200 bg-white px-3 py-2 dark:border-slate-600 dark:bg-slate-900">
                  <div className="mb-0.5 font-medium text-slate-500 dark:text-slate-400">
                    <span className="font-mono">{c.path}</span> line {c.start_line}
                    {c.outdated && ' · outdated'}
                  </div>
                  <p className="whitespace-pre-wrap text-slate-700 dark:text-slate-300">{c.body}</p>
                </div>
              ))}
            </section>
          )}
          <section className="px-4 py-4 text-xs">
            <div className="mb-1 flex items-center gap-2 font-medium text-slate-600 dark:text-slate-300">
              Prompt preview
              <button
                onClick={() => onPreviewKindChange('submit')}
                disabled={comments.length === 0}
                className={`rounded px-2 py-0.5 disabled:cursor-not-allowed disabled:opacity-50 ${previewKind === 'submit' ? 'bg-blue-600 text-white' : 'border border-slate-300 dark:border-slate-600'}`}
              >
                Submit
              </button>
              <button
                onClick={() => onPreviewKindChange('approve')}
                className={`rounded px-2 py-0.5 ${previewKind === 'approve' ? 'bg-blue-600 text-white' : 'border border-slate-300 dark:border-slate-600'}`}
              >
                Approve
              </button>
            </div>
            <pre className="max-w-[100ch] whitespace-pre-wrap rounded border border-slate-200 bg-slate-50 p-3 text-slate-800 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200">
              {previewText ?? 'Building the prompt…'}
            </pre>
          </section>
        </main>
      </div>
    </div>
  );
}
