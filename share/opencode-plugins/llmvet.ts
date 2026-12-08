import { tool, type Plugin } from "@opencode-ai/plugin"
import { spawn, type ChildProcess } from "node:child_process"

type LlmvetResult = {
  stdout: string
  stderr: string
  exitCode: number
}

// Kept in step with share/llmvet-core.ts, which the pi and oh-my-pi
// extensions share; this plugin ships as a single file and cannot import it.
const LLMVET_UPGRADE_MESSAGE =
  "llmvet printed no decision as JSON: this integration needs llmvet 0.5 or newer. " +
  "Upgrade llmvet, make sure it is first on PATH, and try again."

/** The decision `llmvet --json` prints: the `decision` field says which. */
type LlmvetDecision = {
  decision: "submit" | "approve" | "discard"
  text?: string
}

type LlmvetOutcome =
  | { kind: "aborted" }
  | { kind: "comments"; text: string }
  | { kind: "approved" }
  | { kind: "approvedWithNotes"; text: string }

function startLlmvet(
  onUrl: (url: string) => void,
  signal: AbortSignal,
): Promise<LlmvetResult> {
  return new Promise<LlmvetResult>((resolve, reject) => {
    const proc: ChildProcess = spawn("llmvet", ["--json"], {
      stdio: ["ignore", "pipe", "pipe"],
    })

    let stdout = ""
    let stderr = ""
    let urlShown = false

    proc.stdout!.on("data", (data: Buffer) => {
      stdout += data.toString()
    })

    proc.stderr!.on("data", (data: Buffer) => {
      stderr += data.toString()
      if (!urlShown) {
        const urlMatch = stderr.match(/review \S+ open at (\S+)/)
        if (urlMatch) {
          urlShown = true
          onUrl(urlMatch[1])
        }
      }
    })

    const onAbort = () => {
      proc.kill("SIGTERM")
      reject(new Error("llmvet review was aborted"))
    }

    if (signal.aborted) {
      onAbort()
      return
    }
    signal.addEventListener("abort", onAbort, { once: true })

    proc.on("close", (code) => {
      signal.removeEventListener("abort", onAbort)
      resolve({ stdout, stderr, exitCode: code ?? 0 })
    })

    proc.on("error", (err) => {
      signal.removeEventListener("abort", onAbort)
      reject(err)
    })
  })
}

/** llmvet's own error lines, without the review URL it printed earlier. */
function failureMessage(result: LlmvetResult): string {
  // An llmvet older than 0.5 rejects --json as an unknown flag.
  if (/flag provided but not defined/.test(result.stderr)) {
    return LLMVET_UPGRADE_MESSAGE
  }
  const lines = result.stderr
    .split("\n")
    .filter((line) => line !== "" && !/review \S+ open at \S+/.test(line))
  return lines.length
    ? lines.join("\n")
    : `llmvet exited with code ${result.exitCode}`
}

/**
 * Read the outcome from what `llmvet --json` printed. The JSON decides the
 * outcome; the exit code only tells an interrupted run (130 with nothing
 * printed) from a failure.
 */
function readOutcome(result: LlmvetResult): LlmvetOutcome {
  const output = result.stdout.trim()
  if (!output) {
    if (result.exitCode === 130) {
      // The client was interrupted, which aborts the review.
      return { kind: "aborted" }
    }
    throw new Error(failureMessage(result))
  }

  let decision: Partial<LlmvetDecision> | null
  try {
    decision = JSON.parse(output)
  } catch {
    throw new Error(LLMVET_UPGRADE_MESSAGE)
  }
  const text = typeof decision?.text === "string" ? decision.text : ""

  switch (decision?.decision) {
    case "submit":
      return { kind: "comments", text }
    case "approve":
      return text ? { kind: "approvedWithNotes", text } : { kind: "approved" }
    case "discard":
      return { kind: "aborted" }
    default:
      throw new Error(LLMVET_UPGRADE_MESSAGE)
  }
}

export const LlmvetPlugin: Plugin = async ({ client }) => {
  return {
    tool: {
      llmvet: tool({
        description:
          "Run a human code review of the uncommitted changes with llmvet. " +
          "The llmvet service must be running (`llmvet serve`, or the systemd user unit llmvet.socket). " +
          "The tool shows the review URL, then blocks until the reviewer finishes: they submit comments " +
          "to address, approve (with or without notes; no changes are required), or discard the review. " +
          "Use this when the user asks to review changes, run a code review, or requests human-in-the-loop review.",
        args: {},
        async execute(_args, ctx) {
          ctx.metadata({ title: "⏳ Waiting for review…" })

          try {
            const result = await startLlmvet(
              (url) => {
                // Show the review URL as a toast so the user can open it
                client.tui.showToast({
                  body: {
                    message: `Review URL: ${url}`,
                    variant: "info",
                    duration: 30000,
                  },
                })
                ctx.metadata({ title: `⏳ Review: ${url}` })
              },
              ctx.abort,
            )

            // An approval with notes is an approval: the notes are the
            // reviewer's text (it says so), not changes requested.
            const outcome = readOutcome(result)
            if (outcome.kind === "comments") {
              ctx.metadata({ title: "Review: comments received" })
              return outcome.text
            }
            if (outcome.kind === "approvedWithNotes") {
              ctx.metadata({ title: "Review: approved with notes" })
              return outcome.text
            }
            if (outcome.kind === "approved") {
              ctx.metadata({ title: "Review approved" })
              return "The code review was approved with no comments."
            }
            ctx.metadata({ title: "Review discarded" })
            return "The code review was discarded by the reviewer."
          } catch (err) {
            const message = err instanceof Error ? err.message : String(err)
            if (message.includes("ENOENT")) {
              ctx.metadata({ title: "llmvet not found" })
              return "llmvet binary not found on PATH. Make sure it is installed."
            }
            if (message.includes("aborted")) {
              ctx.metadata({ title: "Review aborted" })
              return "The code review was aborted."
            }
            ctx.metadata({ title: "Review error" })
            return `Failed to run llmvet: ${message}`
          }
        },
      }),
    },
  }
}
