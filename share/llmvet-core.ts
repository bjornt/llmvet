/**
 * Shared llmvet core for the pi and oh-my-pi extensions.
 *
 * Owns the host-agnostic pieces: running the llmvet client against the
 * running llmvet service, surfacing the review URL, reading the decision
 * it prints as JSON, and mapping the outcome to the user-message /
 * tool-result shapes each runtime expects.
 *
 * Host-specific concerns live in the thin per-runtime wrappers under
 * share/pi-extensions/ and share/oh-my-pi-extensions/:
 *   - package import scope (@earendil-works vs @oh-my-pi)
 *   - parameter schema library (typebox Type vs pi.zod)
 *   - the pi-only tool-result `terminate` flag and promptSnippet/guidelines
 *     fields (oh-my-pi's AgentToolResult/ToolDefinition have neither)
 *
 * Uses node:child_process (not Bun.spawn) deliberately: this module is shared
 * with pi, whose runtime may not expose Bun globals. child_process works
 * identically under both Bun and Node.
 */

import { spawn, type ChildProcess } from "node:child_process";

export interface LlmvetResult {
	stdout: string;
	stderr: string;
	exitCode: number;
	/** The review was cancelled before llmvet exited on its own. */
	cancelled: boolean;
}

export type LlmvetOutcome =
	| { kind: "aborted" }
	| { kind: "error"; message: string }
	| { kind: "comments"; text: string }
	| { kind: "approved" }
	| { kind: "approvedWithNotes"; text: string };

/**
 * Minimal structural slice of the host ExtensionContext used by runReview.
 * Both pi and oh-my-pi expose `ui.notify` and `ui.setStatus` with these
 * shapes, so the real context is structurally assignable.
 */
export interface LlmvetContext {
	ui: {
		notify(message: string, level: "info" | "error"): void;
		setStatus(key: string, text: string | undefined): void;
	};
}

export function startLlmvet(
	onUrl: (url: string) => void,
	onStatus: (text: string | undefined) => void,
): Promise<LlmvetResult> & { cancel: () => void } {
	let cancelled = false;
	let resolveFn!: (result: LlmvetResult) => void;
	let rejectFn!: (err: Error) => void;

	const promise = new Promise<LlmvetResult>((resolve, reject) => {
		resolveFn = resolve;
		rejectFn = reject;
	});

	const proc: ChildProcess = spawn("llmvet", ["--json"], {
		stdio: ["ignore", "pipe", "pipe"],
	});

	let stdout = "";
	let stderr = "";
	let urlShown = false;

	proc.stdout!.on("data", (data: Buffer) => {
		stdout += data.toString();
	});

	proc.stderr!.on("data", (data: Buffer) => {
		stderr += data.toString();

		// Look for the URL line (may span chunks)
		if (!urlShown) {
			const urlMatch = stderr.match(/review \S+ open at (\S+)/);
			if (urlMatch) {
				urlShown = true;
				onUrl(urlMatch[1]);
				onStatus(`⏳ Review: ${urlMatch[1]}`);
			}
		}
	});

	proc.on("close", (code) => {
		onStatus(undefined);
		resolveFn({ stdout, stderr, exitCode: code ?? 0, cancelled });
	});

	proc.on("error", (err) => {
		onStatus(undefined);
		rejectFn(err);
	});

	return Object.assign(promise, {
		cancel() {
			cancelled = true;
			proc.kill("SIGTERM");
		},
	});
}

/** The decision `llmvet --json` prints: the `decision` field says which. */
interface LlmvetDecision {
	decision: "submit" | "approve" | "discard";
	text?: string;
}

const LLMVET_UPGRADE_MESSAGE =
	"llmvet printed no decision as JSON: this integration needs llmvet 0.5 or newer. " +
	"Upgrade llmvet, make sure it is first on PATH, and try again.";

/**
 * Read the outcome from what `llmvet --json` printed. The JSON decides the
 * outcome; the exit code only tells an interrupted run (130 with nothing
 * printed) from a failure.
 */
export function readOutcome(result: LlmvetResult): LlmvetOutcome {
	if (result.cancelled) return { kind: "aborted" };

	const output = result.stdout.trim();
	if (!output) {
		// Exit 130 with no decision: the client was interrupted, which aborts the review.
		if (result.exitCode === 130) return { kind: "aborted" };
		return { kind: "error", message: failureMessage(result) };
	}

	let decision: unknown;
	try {
		decision = JSON.parse(output);
	} catch {
		return { kind: "error", message: LLMVET_UPGRADE_MESSAGE };
	}
	const parsed = decision as Partial<LlmvetDecision> | null;
	const text = typeof parsed?.text === "string" ? parsed.text : "";

	switch (parsed?.decision) {
		case "submit":
			return { kind: "comments", text };
		case "approve":
			return text ? { kind: "approvedWithNotes", text } : { kind: "approved" };
		case "discard":
			return { kind: "aborted" };
		default:
			return { kind: "error", message: LLMVET_UPGRADE_MESSAGE };
	}
}

/** llmvet's own error lines, without the review URL it printed earlier. */
function failureMessage(result: LlmvetResult): string {
	// An llmvet older than 0.5 rejects --json as an unknown flag.
	if (/flag provided but not defined/.test(result.stderr)) return LLMVET_UPGRADE_MESSAGE;
	const lines = result.stderr
		.split("\n")
		.filter((line) => line !== "" && !/review \S+ open at \S+/.test(line));
	return lines.length ? lines.join("\n") : `llmvet exited with code ${result.exitCode}`;
}

export async function runReview(ctx: LlmvetContext): Promise<LlmvetOutcome> {
	try {
		const proc = startLlmvet(
			(url) => ctx.ui.notify(`Review URL: ${url}`, "info"),
			(text) => ctx.ui.setStatus("llmvet", text),
		);
		return readOutcome(await proc);
	} catch (err) {
		const message = err instanceof Error ? err.message : String(err);
		if (message.includes("ENOENT")) {
			return { kind: "error", message: "llmvet binary not found on PATH" };
		}
		return { kind: "error", message: `Failed to run llmvet: ${message}` };
	}
}

// --- Shared copy -----------------------------------------------------------

export const LLMVET_TOOL_DESCRIPTION =
	"Run a human code review of the uncommitted changes with llmvet. " +
	"The llmvet service must be running (`llmvet serve`, or the systemd user unit llmvet.socket). " +
	"The tool shows the review URL, then blocks until the reviewer finishes: they submit comments " +
	"to address, approve (with or without notes; no changes are required), or discard the review. " +
	"Use this when the user asks to review changes or run llmvet.";

export const LLMVET_ABORTED_USER_MESSAGE =
	"The code review was discarded by the reviewer. No action needed.";
export const LLMVET_APPROVED_USER_MESSAGE =
	"The code review was approved with no comments. No changes needed.";

export const LLMVET_ABORTED_TOOL_TEXT = "The code review was discarded by the reviewer.";
export const LLMVET_APPROVED_TOOL_TEXT = "The code review was approved with no comments.";

// --- Outcome mapping -------------------------------------------------------

export type LlmvetCommandAction =
	| { kind: "notify"; message: string }
	| { kind: "send"; message: string };

/** Map a review outcome to the action a /llmvet command handler should take. */
export function llmvetCommandAction(outcome: LlmvetOutcome): LlmvetCommandAction {
	switch (outcome.kind) {
		case "aborted":
			return { kind: "send", message: LLMVET_ABORTED_USER_MESSAGE };
		case "error":
			return { kind: "notify", message: outcome.message };
		case "comments":
			return { kind: "send", message: outcome.text };
		case "approved":
			return { kind: "send", message: LLMVET_APPROVED_USER_MESSAGE };
		case "approvedWithNotes":
			return { kind: "send", message: outcome.text };
	}
}

export interface LlmvetToolResult {
	content: { type: "text"; text: string }[];
	details: { action: "aborted" | "submit" | "approve" };
	/**
	 * End the agent turn after this tool result. pi supports this on
	 * AgentToolResult; oh-my-pi does not, so its wrapper passes terminate:false
	 * and the field is omitted. Only set for submit/approve outcomes.
	 */
	terminate?: boolean;
}

/**
 * Build a tool result for a non-error review outcome.
 *
 * An approved-with-notes outcome carries action "approve", like a plain
 * approval: the notes are the reviewer's text (it says so itself), not
 * changes requested.
 *
 * Callers must handle the `error` outcome themselves (by throwing), since a
 * tool result cannot represent it.
 */
export function llmvetToolResult(
	outcome: Exclude<LlmvetOutcome, { kind: "error" }>,
	options: { terminate: boolean },
): LlmvetToolResult {
	switch (outcome.kind) {
		case "aborted":
			return {
				content: [{ type: "text", text: LLMVET_ABORTED_TOOL_TEXT }],
				details: { action: "aborted" },
			};
		case "comments":
			return {
				content: [{ type: "text", text: outcome.text }],
				details: { action: "submit" },
				...(options.terminate ? { terminate: true } : {}),
			};
		case "approved":
			return {
				content: [{ type: "text", text: LLMVET_APPROVED_TOOL_TEXT }],
				details: { action: "approve" },
				...(options.terminate ? { terminate: true } : {}),
			};
		case "approvedWithNotes":
			return {
				content: [{ type: "text", text: outcome.text }],
				details: { action: "approve" },
				...(options.terminate ? { terminate: true } : {}),
			};
	}
}
