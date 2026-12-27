// Shared log row helpers for Dashboard and Logs.

import type { LogRow } from "@/lib/types"

export interface LogsPage {
  rows: LogRow[]
  next_cursor: string | null
}

export function rowTokens(r: LogRow): number | null {
  if (r.prompt_tokens === null && r.completion_tokens === null) return null
  return (r.prompt_tokens ?? 0) + (r.completion_tokens ?? 0)
}
