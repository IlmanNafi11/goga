import { describe, expect, test } from "bun:test"
import { refreshRequest, REFRESH_TIMEOUT_MS, withTimeout } from "../src/lib/timeout"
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

describe("refreshRequest (O34 production wrapper)", () => {
  test("applies the 30s deadline and forwards the abort signal to fetch", async () => {
    expect(REFRESH_TIMEOUT_MS).toBe(30_000)

    const realSetTimeout = globalThis.setTimeout
    const realFetch = globalThis.fetch
    let scheduledMs: number | undefined
    let seenSignal: AbortSignal | undefined
    let fetchPath = ""
    let fetchInit: RequestInit | undefined

    globalThis.setTimeout = ((fn: () => void, ms: number) => {
      scheduledMs = ms
      // Trigger the deadline synchronously so the test never waits 30s.
      fn()
      return 1 as unknown as ReturnType<typeof setTimeout>
    }) as typeof setTimeout
    globalThis.fetch = ((path: string, init: RequestInit) => {
      fetchPath = path
      fetchInit = init
      seenSignal = init.signal ?? undefined
      return Promise.reject(new DOMException("Aborted", "AbortError"))
    }) as typeof fetch

    try {
      const outcome = await refreshRequest<{ ok: boolean }>("/providers/1/models/refresh", {
        method: "POST",
      })
      expect(scheduledMs).toBe(30_000)
      expect(fetchPath).toBe("/admin/api/providers/1/models/refresh")
      expect(fetchInit?.method).toBe("POST")
      expect(outcome.ok).toBe(false)
      expect(isAbort(outcome.error)).toBe(true)
      expect(seenSignal?.aborted).toBe(true)
    } finally {
      globalThis.setTimeout = realSetTimeout
      globalThis.fetch = realFetch
    }
  })
})
