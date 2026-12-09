export type ReviewState = "open" | "disconnected" | "finished" | "aborted";

export type DecisionKind = "submit" | "approve" | "discard";

export type Side = "old" | "new";

export interface Summary {
  id: string;
  url: string;
  title?: string;
  demo?: boolean;
  repo: { name: string; toplevel: string; branch?: string };
  scope: {
    requested: string;
    base_expr?: string;
    tip_expr?: string;
    base?: string;
    head?: string;
    branch?: string;
  };
  host_label: string;
  credential: string;
  trusted: boolean;
  state: ReviewState;
  client_connected: boolean;
  decision_delivered?: boolean;
  decision_kind?: DecisionKind;
  fingerprint?: string;
  stack_version: number;
  stack_events: number;
  comments_version: number;
  comments: number;
  created: string;
  updated: string;
  finished?: string;
  head?: string;
  branch?: string;
}

export interface LayerStats {
  files: number;
  added: number;
  deleted: number;
  untracked?: number;
}

export interface Person {
  name: string;
  email: string;
  date: string;
}

export interface Commit {
  sha: string;
  short: string;
  parents: string[];
  subject: string;
  body: string;
  author: Person;
  committer: Person;
  signature: { status: string; signer?: string; key?: string };
  stats: LayerStats;
}

export interface Stack {
  fingerprint: string;
  // Set by the daemon when answered from its cache while the client is away.
  stale?: boolean;
  head: string;
  branch: string;
  uncommitted?: {
    staged: LayerStats;
    unstaged: LayerStats;
  };
  commits: Commit[] | null;
  base?: Commit | null;
  more_history: boolean;
  warnings?: string[] | null;
}

export interface View {
  kind: string;
  from?: string;
  to?: string;
}

export interface Version {
  kind: string;
  sha?: string;
}

export interface Line {
  type: "context" | "insert" | "delete";
  old: number | null;
  new: number | null;
  content: string;
}

export interface Hunk {
  old_start: number;
  old_lines: number;
  new_start: number;
  new_lines: number;
  section?: string;
  lines: Line[];
}

export interface File {
  path: string;
  old_path: string;
  status: "modified" | "added" | "deleted" | "renamed" | "copied" | "unmerged";
  old_mode?: string;
  new_mode?: string;
  old_oid?: string;
  new_oid?: string;
  kind: "text" | "binary" | "symlink" | "submodule" | "special" | "too_large" | "nested";
  binary?: boolean;
  size?: number;
  lossy?: boolean;
  untracked?: boolean;
  converted?: boolean;
  hunks: Hunk[];
}

export interface ViewDiff {
  view: View;
  // Set by the daemon when answered from its cache while the client is away.
  stale?: boolean;
  label: string;
  description: string;
  old: Version;
  new: Version;
  etag: string;
  too_large?: boolean;
  truncated?: boolean;
  warnings?: string[];
  files: File[];
}

export interface Comment {
  id: string;
  view: View | null;
  view_label?: string;
  etag?: string;
  path?: string;
  old_path?: string;
  side?: Side;
  start_line?: number;
  end_line?: number;
  line_kinds?: "added" | "removed" | "unchanged" | "mixed";
  outdated?: boolean;
  body: string;
  created: string;
  updated: string;
}

// The body of POST /comments: a line comment names the view it was made on
// and the ETag of the diff the browser had shown; the overall comment is
// {body} only.
export type CommentInput =
  | { view: string; etag: string; path: string; side: Side; start_line: number; end_line: number; body: string }
  | { body: string };

export interface Decision {
  kind: DecisionKind;
  text: string;
  json: unknown;
}

export interface ComposerTarget {
  path: string;
  side: Side;
  line: number;
  editId?: string;
}
