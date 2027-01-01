// Shared query builder for the cursor-paginated log screens (plan v16 K7).
// Logs passes a window (from/to) plus the status filter; Dashboard passes
// only limit and cursor, letting the server default the window to 24 h.

export type LogWindow = { from: Date; to: Date }

export function buildWindowQuery(
  win: LogWindow | null,
  opts: { limit?: number; cursor?: string | null; statusGroup?: "success" | "error" } = {},
): URLSearchParams {
  const qs = new URLSearchParams()
  if (opts.limit !== undefined) qs.set("limit", String(opts.limit))
  if (win) {
    qs.set("from", win.from.toISOString())
    qs.set("to", win.to.toISOString())
  }
  if (opts.statusGroup) qs.set("status_group", opts.statusGroup)
  if (opts.cursor) qs.set("cursor", opts.cursor)
  return qs
}
