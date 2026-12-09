import { useEffect, useRef, useState } from 'react';
import api, { ApiError, errorMessage, isUnauthorized } from '../api';
import { defaultView, viewId } from '../format';
import { settle, usePolling } from '../hooks/usePolling';
import DiffViewer from './DiffViewer';
import type { Navigate } from '../App';
import type { ComposerTarget, Comment, Decision, DecisionKind, Stack, Summary, ViewDiff } from '../types';

type ErrorKey = 'summary' | 'stack' | 'view' | 'comments' | 'prompt' | 'action';

interface Props {
  id: string;
  navigate: Navigate;
}

export default function ReviewPage({ id, navigate }: Props) {
  const [summary, setSummary] = useState<Summary | null>(null);
  const [stack, setStack] = useState<Stack | null>(null);
  const [diff, setDiff] = useState<ViewDiff | null>(null);
  const [comments, setComments] = useState<Comment[]>([]);
  const [selectedView, setSelectedView] = useState<string | null>(null);
  const [viewReload, setViewReload] = useState(0);
  const [composer, setComposer] = useState<ComposerTarget | null>(null);
  const [decision, setDecision] = useState<Decision | null>(null);
  const [previewKind, setPreviewKind] = useState<'submit' | 'approve'>('submit');
  const [preview, setPreview] = useState<{ kind: string; text: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const [errors, setErrors] = useState<Partial<Record<ErrorKey, string>>>({});
  const etagRef = useRef<string | undefined>(undefined);

  const setError = (key: ErrorKey, message: string | null) => setErrors((prev) => ({ ...prev, [key]: message }));

  // report shows a request's error, and sends a lapsed session to the login page.
  const report = (key: ErrorKey, err: unknown) => {
    setError(key, errorMessage(err));
    if (isUnauthorized(err)) navigate('/login');
  };

  // track settles one request: its result goes to onData, its error to report.
  const track = <T,>(run: () => Promise<T>, isCurrent: () => boolean, key: ErrorKey, onData: (data: T) => void) =>
    settle(run, isCurrent, onData, (err) => report(key, err));

  usePolling((isCurrent) => track(() => api.review(id), isCurrent, 'summary', setSummary), 2000, [id, navigate]);

  const stackVersion = summary?.stack_version;
  usePolling(
    (isCurrent) =>
      stackVersion === undefined
        ? Promise.resolve()
        : track(() => api.stack(id), isCurrent, 'stack', setStack),
    0,
    // The stack is fetched again when the client reports a change (the
    // fingerprint), when the daemon holds a new one (stack_version), and
    // after every stack_changed event (stack_events): one that only says
    // the signature checks finished changes neither of the others.
    [id, stackVersion, summary?.fingerprint, summary?.stack_events],
  );

  const view = selectedView ?? defaultView(stack);
  // A view is loaded again when the client reports a change; a 304 keeps
  // the shown diff.
  const fingerprint = summary?.fingerprint ?? '';
  usePolling(
    async (isCurrent) => {
      if (!view) return;
      try {
        const { diff, etag } = await api.view(id, view, etagRef.current);
        if (!isCurrent()) return;
        if (diff) setDiff(diff);
        etagRef.current = etag || undefined;
        setError('view', null);
      } catch (err) {
        if (isCurrent()) report('view', err);
      }
    },
    0,
    [id, view, fingerprint, viewReload],
  );

  const commentsVersion = summary?.comments_version;
  const refreshComments = usePolling(
    (isCurrent) =>
      commentsVersion === undefined
        ? Promise.resolve()
        : track(() => api.comments(id), isCurrent, 'comments', setComments),
    0,
    [id, commentsVersion],
  );

  // The prompt preview follows the comments, the stack (its scope line
  // names the HEAD) and the decision it previews, after the reviewer has
  // stopped typing changes.
  useEffect(() => {
    if (commentsVersion === undefined || stackVersion === undefined) return;
    let live = true;
    const timer = setTimeout(() => {
      api
        .prompt(id, previewKind)
        .then(
          (p) => {
            if (live) {
              setPreview({ kind: previewKind, text: p.text });
              setError('prompt', null);
            }
          },
          (err) => {
            if (live) setError('prompt', errorMessage(err));
          },
        );
    }, 300);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [id, previewKind, commentsVersion, stackVersion]);

  const saveComment = async (target: ComposerTarget, body: string): Promise<boolean> => {
    if (!diff) return false;
    setError('action', null);
    try {
      if (target.editId) {
        await api.editComment(id, target.editId, body);
      } else {
        await api.createComment(id, {
          view: viewId(diff.view),
          etag: diff.etag,
          path: target.path,
          side: target.side,
          start_line: target.line,
          end_line: target.line,
          body,
        });
      }
      setComposer(null);
      refreshComments();
      return true;
    } catch (err) {
      report('action', err);
      // The diff moved under the comment: show the new one and let the
      // reviewer save again; the composer keeps its text.
      if (err instanceof ApiError && err.status === 409 && !target.editId) {
        etagRef.current = undefined;
        setViewReload((n) => n + 1);
      }
      return false;
    }
  };

  const saveOverall = async (body: string, editId?: string): Promise<boolean> => {
    setError('action', null);
    try {
      if (editId) await api.editComment(id, editId, body);
      else await api.createComment(id, { body });
      refreshComments();
      return true;
    } catch (err) {
      report('action', err);
      return false;
    }
  };

  const deleteComment = async (cid: string) => {
    setError('action', null);
    try {
      await api.deleteComment(id, cid);
      refreshComments();
    } catch (err) {
      report('action', err);
    }
  };

  const finish = async (kind: DecisionKind) => {
    if (kind === 'discard' && !window.confirm('Discard this review? Its comments are dropped and nothing is sent.')) return;
    setBusy(true);
    setError('action', null);
    try {
      setDecision(await api.finish(id, kind));
    } catch (err) {
      report('action', err);
    } finally {
      setBusy(false);
    }
  };

  const ended = summary?.state === 'finished' || summary?.state === 'aborted';
  const endDecision: Decision | null =
    decision ??
    (ended && summary
      ? { kind: summary.decision_kind ?? (summary.state === 'aborted' ? 'discard' : 'approve'), text: '', json: null }
      : null);

  return (
    <DiffViewer
      summary={summary}
      stack={stack}
      diff={diff && view && viewId(diff.view) === view ? diff : null}
      view={view}
      comments={comments}
      composer={composer}
      onStartComposer={setComposer}
      onCancelComposer={() => setComposer(null)}
      onSaveComment={saveComment}
      onSaveOverall={saveOverall}
      onDeleteComment={deleteComment}
      onViewChange={setSelectedView}
      previewKind={previewKind}
      onPreviewKindChange={setPreviewKind}
      previewText={preview?.kind === previewKind ? preview.text : null}
      busy={busy}
      onFinish={finish}
      decision={endDecision}
      errors={Object.values(errors).filter((m): m is string => !!m)}
    />
  );
}
