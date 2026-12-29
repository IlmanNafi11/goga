// Shared abort deadline for O34's refresh request. The server bounds its
// upstream call to 10 s; the UI still needs its own 30 s bound for a hung
// connection before headers are received (contracts.md, O34).
import { api, isAbort } from "./api"

export type TimeoutOutcome<T> =
  | { ok: true; value: T; error?: undefined }
  | { ok: false; value?: undefined; error: unknown }

export const REFRESH_TIMEOUT_MS = 30_000

/** Runs api() with an AbortController and clears the timer in every path. */
export async function withTimeout<T>(
  request: (path: string, opts: { method?: string; signal?: AbortSignal }) => Promise<T>,
  path: string,
  opts: { timeoutMs: number; method?: string },
): Promise<TimeoutOutcome<T>> {
  const ctrl = new AbortController()
  const timer = setTimeout(() => ctrl.abort(), opts.timeoutMs)
  try {
    const value = await request(path, { method: opts.method, signal: ctrl.signal })
    return { ok: true, value }
  } catch (error) {
    return { ok: false, error }
  } finally {
    clearTimeout(timer)
  }
}

/** O34-specific wrapper: 30 s abort, with a stable user-facing reason. */
export async function refreshRequest<T>(
  path: string,
  opts: { method?: string } = {},
): Promise<TimeoutOutcome<T>> {
  return withTimeout<T>(api, path, { ...opts, timeoutMs: REFRESH_TIMEOUT_MS })
}

export function refreshFailureReason(error: unknown): string {
  return isAbort(error) ? "No response within 30s" : "The request failed"
}
