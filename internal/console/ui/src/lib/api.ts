// Thin client for the Goga admin API (/admin/api). Errors carry the machine
// code from the single error envelope so screens can map them.

export class ApiError extends Error {
  status: number
  code: string
  constructor(status: number, code: string, message: string) {
    super(message)
    this.status = status
    this.code = code
  }
}

let onUnauthorized: (() => void) | null = null

/** Registers the handler invoked when a console call answers 401. */
export function setUnauthorizedHandler(handler: (() => void) | null) {
  onUnauthorized = handler
}

type opts = { method?: string; body?: unknown; signal?: AbortSignal }

export async function api<T = unknown>(path: string, opts: opts = {}): Promise<T> {
  const { method = "GET", body, signal } = opts
  const res = await fetch("/admin/api" + path, {
    method,
    credentials: "same-origin",
    headers: body === undefined ? undefined : { "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
    signal,
  })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => null)
  if (!res.ok) {
    const err = data?.error ?? { code: `http_${res.status}`, message: res.statusText }
    if (res.status === 401 && onUnauthorized) onUnauthorized()
    throw new ApiError(
      res.status,
      typeof err.code === "string" ? err.code : String(err.code),
      typeof err.message === "string" ? err.message : res.statusText,
    )
  }
  return data as T
}

export const isAbort = (e: unknown) => e instanceof DOMException && e.name === "AbortError"
