// Shared probe result helpers for Providers (O18) and Routing rules (O24).
// Copy source: specs/providers.md and specs/routing-rules.md.

import type { ProbeResult, RuleProbeResult } from "@/lib/types"
import { formatProbeLatency } from "@/lib/format"

/** Maps a provider probe response (or timeout) to the reason copy from specs/providers.md. */
export function probeReason(res: ProbeResult | null): string {
  if (!res) return "No response within 30s"
  if (res.http_status === 401 || res.error_code === "invalid_api_key") return "API key rejected"
  if (res.http_status === 404 || res.error_code === "not_found") return "Model not found at this provider"
  if (res.http_status === 429 || res.error_code === "rate_limited") return "Rate limited by provider"
  if (res.error_code === "no_provider_configured") return "No enabled connection on this provider"
  if (res.http_status >= 500) return `Upstream error ${res.http_status}`
  if (res.http_status === 0) {
    return /30s|timeout|timed out/i.test(res.message) ? "No response within 30s" : res.message || "No response within 30s"
  }
  return res.message || "Probe failed"
}

/** Reason copy for one failed rule-probe hop. */
export function hopProbeReason(hop: {
  http_status: number
  error_code: string
  message: string
}): string {
  if (hop.error_code === "invalid_api_key" || hop.http_status === 401) return "API key rejected"
  if (hop.error_code === "not_found" || hop.http_status === 404) return "Model not found at this provider"
  if (hop.error_code === "rate_limited" || hop.http_status === 429) return "Rate limited by provider"
  if (hop.error_code === "no_provider_configured") return "No enabled connection on this provider"
  if (hop.error_code === "provider_not_found") return "Provider not found"
  if (hop.http_status >= 500) return `Upstream error ${hop.http_status}`
  if (hop.http_status === 0) {
    return /30s|timeout|timed out/i.test(hop.message) ? "No response within 30s" : hop.message || "No response within 30s"
  }
  return hop.message || "Probe failed"
}

export interface RuleProbeToastCopy {
  kind: "success" | "warning" | "error"
  title: string
  description: string
}

/**
 * Builds the rule probe toast copy (specs/routing-rules.md "Probe (rule
 * row/button)"). Hop failure lists are truncated to the first 3 then
 * "and N more".
 */
export function ruleProbeToastCopy(res: RuleProbeResult): RuleProbeToastCopy {
  if (res.ok && res.answered) {
    const answered = res.answered
    const answeredLabel = `${answered.provider_name || `#${answered.provider_id}`}/${answered.model}`
    if (answered.role === "target") {
      const target = res.hops.find((h) => h.hop === 0)
      return {
        kind: "success",
        title: `Probe passed — ${res.identifier}`,
        description: `TTFT ${Math.round(target?.ttft_ms ?? 0)} ms · Latency ${formatProbeLatency(target?.latency_ms ?? 0)} · Target ${answeredLabel} answered.`,
      }
    }
    const target = res.hops.find((h) => h.hop === 0)
    const fallbackCount = res.hops.length - 1
    return {
      kind: "warning",
      title: `Probe passed via fallback — ${answeredLabel}`,
      description: `Target ${target ? `${target.provider_name || `#${target.provider_id}`}/${target.model}` : "hop"} failed first (${target ? hopProbeReason(target) : "Probe failed"}). Fallback ${answered.hop} of ${fallbackCount} answered.`,
    }
  }
  const failed = res.hops.map((hop) => {
    const name = `${hop.provider_name || `#${hop.provider_id}`}/${hop.model}`
    const reason = hopProbeReason(hop)
    return hop.role === "target" ? `Target: ${reason}` : `Fallback ${hop.hop} ${name}: ${reason}`
  })
  const shown = failed.slice(0, 3)
  const rest = failed.length - shown.length
  const suffix = rest > 0 ? ` and ${rest} more` : ""
  return {
    kind: "error",
    title: `Probe failed — ${res.identifier}`,
    description: `${shown.join(". ")}.${suffix} No fallback answered.`,
  }
}
