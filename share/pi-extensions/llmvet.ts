/**
 * llmvet Extension for pi
 *
 * Registers /llmvet command and llmvet tool. Runs `llmvet --json` against
 * the running llmvet service, shows the review URL from stderr, waits for
 * the human reviewer, reads the decision from stdout, and sends its text
 * as a prompt to the agent.
 *
 * - Reviewer submits comments → comments are sent as a user message
 * - Reviewer approves, with or without notes → approval sent
 * - Reviewer discards → discard message sent
 *
 * The process/spawn and outcome-mapping logic is shared with the oh-my-pi
 * extension via ../llmvet-core.ts. This wrapper only supplies the
 * pi-specific bits: the @earendil-works import scope, the typebox parameter
 * schema, and the pi-only tool-result `terminate` flag and
 * promptSnippet/promptGuidelines fields.
 */

import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import {
	LLMVET_TOOL_DESCRIPTION,
	llmvetCommandAction,
	llmvetToolResult,
	runReview,
} from "../llmvet-core";

// pi-only tool metadata fields (oh-my-pi's ToolDefinition has neither).
const LLMVET_PROMPT_SNIPPET = "Run a human-in-the-loop code review via llmvet";
const LLMVET_PROMPT_GUIDELINES = [
	"Use llmvet when the user asks to review changes, run a code review, or requests human-in-the-loop review.",
];

export default function (pi: ExtensionAPI) {
	// /llmvet command — user-triggered review
	pi.registerCommand("llmvet", {
		description: "Start a code review with llmvet",
		handler: async (_args, ctx: ExtensionContext) => {
			const action = llmvetCommandAction(await runReview(ctx));
			if (action.kind === "notify") {
				ctx.ui.notify(action.message, "error");
			} else {
				pi.sendUserMessage(action.message);
			}
		},
	});

	// llmvet tool — agent-triggered review
	pi.registerTool({
		name: "llmvet",
		label: "Code Review",
		description: LLMVET_TOOL_DESCRIPTION,
		promptSnippet: LLMVET_PROMPT_SNIPPET,
		promptGuidelines: LLMVET_PROMPT_GUIDELINES,
		parameters: Type.Object({}),
		async execute(_toolCallId, _params, _signal, _onUpdate, ctx) {
			const outcome = await runReview(ctx);
			if (outcome.kind === "error") throw new Error(outcome.message);
			return llmvetToolResult(outcome, { terminate: true });
		},
	});
}
