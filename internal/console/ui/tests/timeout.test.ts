import { describe, expect, test } from "bun:test"
import { withTimeout } from "../src/lib/timeout"
import { isAbort } from "../src/lib/api"

describe("withTimeout (O34)", () => {
  test("aborts a hanging request after the deadline and reports an abort", async () => {
    let seenSignal: AbortSignal | undefined
    const hanging = (_path: string, opts: { signal?: AbortSignal }) => {
      seenSignal = opts.signal
      return new Promise<never>((_resolve, reject) => {
        opts.signal?.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")))
      })
    }

    const start = Date.now()
    const outcome = await withTimeout(hanging, "/providers/1/models/refresh", {
      timeoutMs: 25,
      method: "POST",
    })
    const elapsed = Date.now() - start

    expect(outcome.ok).toBe(false)
    expect(isAbort(outcome.error)).toBe(true)
    expect(seenSignal?.aborted).toBe(true)
    expect(elapsed).toBeGreaterThanOrEqual(20)
    expect(elapsed).toBeLessThan(1000)
  })

  test("clears the timer and passes the response through on success", async () => {
    const outcome = await withTimeout(
      async () => ({ ok: true, total: 3 }),
      "/providers/1/models/refresh",
      { timeoutMs: 1000, method: "POST" },
    )
    expect(outcome.ok).toBe(true)
    expect(outcome.value).toEqual({ ok: true, total: 3 })
  })
})
