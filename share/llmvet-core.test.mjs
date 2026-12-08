// Tests of the outcome mapping of llmvet-core.ts, over the four decisions
// llmvet --json prints, the missing service and an interrupted client.
// Run with `npm test` (node --test); the TypeScript is stripped by Node.
import { test } from "node:test";
import assert from "node:assert/strict";
import { readOutcome } from "./llmvet-core.ts";

const report = (decision, text) => JSON.stringify({ decision, review_id: "r_1", url: "http://127.0.0.1:7417/r/r_1", text, comments: [] });

test("submit: comments to address, with the prompt text", () => {
	const out = readOutcome({ stdout: report("submit", "The reviewer left…"), exitCode: 0 });
	assert.deepEqual(out, { kind: "comments", text: "The reviewer left…" });
});

test("approve with notes: an approval that carries the notes, never changes requested", () => {
	const out = readOutcome({ stdout: report("approve", "The reviewer approved…"), exitCode: 0 });
	assert.equal(out.kind, "approvedWithNotes");
	assert.equal(out.text, "The reviewer approved…");
});

test("approve without notes: approved", () => {
	assert.deepEqual(readOutcome({ stdout: report("approve", ""), exitCode: 0 }), { kind: "approved" });
	// Submit and approve both exit 0: the decision decides.
	assert.equal(readOutcome({ stdout: report("submit", "x"), exitCode: 1 }).kind, "comments");
});

test("discard: aborted, with exit code 130", () => {
	assert.deepEqual(readOutcome({ stdout: report("discard", ""), exitCode: 130 }), { kind: "aborted" });
});

test("interrupted: empty stdout and exit 130 is aborted", () => {
	assert.deepEqual(readOutcome({ stdout: "", exitCode: 130, stderr: "llmvet: review r_1 open at http://127.0.0.1:7417/r/r_1\n" }), { kind: "aborted" });
});

test("missing service: the error carries llmvet's message and start hints", () => {
	const stderr = [
		"llmvet: no llmvet service at unix:/run/user/1000/llmvet/client.sock (default): connection refused",
		"Start it with:   systemctl --user enable --now llmvet.socket",
		"Or in a shell:   llmvet serve",
	].join("\n");
	const out = readOutcome({ stdout: "", exitCode: 1, stderr });
	assert.equal(out.kind, "error");
	assert.match(out.message, /no llmvet service at/);
	assert.match(out.message, /systemctl --user enable --now llmvet.socket/);
});

test("stdout that isn't a decision says llmvet is too old", () => {
	const out = readOutcome({ stdout: "The reviewer left the following comments…", exitCode: 0, stderr: "" });
	assert.equal(out.kind, "error");
	assert.match(out.message, /upgrade llmvet/i);
});
