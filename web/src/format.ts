import type { Stack, Summary, View } from './types';

// viewString is the `v` of the view API for the commits view spanning from to to.
export function viewString(from: string, to: string): string {
  return from === to ? from : `${from}-${to}`;
}

// viewId is the `v` of the view API for a view, as the ViewDiff and comments name it.
export function viewId(v: View): string {
  return v.kind === 'commits' ? viewString(v.from ?? '', v.to ?? '') : v.kind;
}

export function sameView(a: View, b: View): boolean {
  return a.kind === b.kind && (a.from ?? '') === (b.from ?? '') && (a.to ?? '') === (b.to ?? '');
}

export interface ViewOption {
  value: string;
  label: string;
}

// viewOptions lists the stack's views for the view select: the uncommitted
// layers, each commit, then the run of all commits.
export function viewOptions(stack: Stack | null): ViewOption[] {
  const commits = stack?.commits ?? [];
  const options: ViewOption[] = [];
  if (stack?.uncommitted) {
    options.push({ value: 'staged', label: 'Staged' }, { value: 'unstaged', label: 'Unstaged' });
  }
  for (const c of commits) {
    options.push({ value: c.sha, label: `${c.short} ${c.subject}` });
  }
  if (commits.length >= 2) {
    options.push({ value: viewString(commits[commits.length - 1].sha, commits[0].sha), label: `All commits (${commits.length})` });
  }
  return options;
}

// defaultView is the view a review opens on: the run of all commits, or the
// unstaged changes when the stack has no commit.
export function defaultView(stack: Stack | null): string | undefined {
  const commits = stack?.commits ?? [];
  if (commits.length === 0) return stack ? 'unstaged' : undefined;
  return viewString(commits[commits.length - 1].sha, commits[0].sha);
}

export function branchText(summary: Summary): string {
  return summary.branch || summary.repo.branch || summary.scope.branch || '';
}
