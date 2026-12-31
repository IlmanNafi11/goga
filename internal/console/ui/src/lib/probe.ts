// Shared probe result helpers for Providers (O18) and Routing rules (O24).
// Copy source: specs/providers.md and specs/routing-rules.md.

import * as React from "react"
import { toast } from "sonner"
import { ApiError, isAbort } from "@/lib/api"
import type { ProbeResult, RuleProbeResult } from "@/lib/types"
import { formatProbeLatency } from "@/lib/format"

/** Shape shared by a provider probe result and one hop of a rule probe. */
export interface ProbeFailureInput {
  http_status: number
  error_code: string
  message: string
}

/**
 * Maps a probe result (provider probe, rule-probe hop, or a transport error)
 * to the reason copy from specs/providers.md and specs/routing-rules.md.
 */
export function probeReason(res: ProbeFailureInput | null): string {
  if (!res) return "No response within 30s"
  if (res.http_status === 401 || res.error_code === "invalid_api_key") return "API key rejected"
  if (res.http_status === 404 || res.error_code === "not_found") return "Model not found at this provider"
  if (res.http_status === 429 || res.error_code === "rate_limited") return "Rate limited by provider"
  if (res.error_code === "no_provider_configured") return "No enabled connection on this provider"
  if (res.error_code === "provider_not_found") return "Provider not found"
  if (res.http_status >= 500) return `Upstream error ${res.http_status}`
  if (res.http_status === 0) {
    return /30s|timeout|timed out/i.test(res.message) ? "No response within 30s" : res.message || "No response within 30s"
  }
  return res.message || "Probe failed"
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
      description: `Target ${target ? `${target.provider_name || `#${target.provider_id}`}/${target.model}` : "hop"} failed first (${target ? probeReason(target) : "Probe failed"}). Fallback ${answered.hop} of ${fallbackCount} answered.`,
    }
  }
  const failed = res.hops.map((hop) => {
    const name = `${hop.provider_name || `#${hop.provider_id}`}/${hop.model}`
    const reason = probeReason(hop)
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

export interface ProbeOutcome {
  kind?: "success" | "warning" | "error"
  title: string
  description: string
  duration?: number
}

/**
 * Builds the toast outcome for a single-target probe (Providers model row and
 * Routing rules hop row). The only per-screen difference is the remediation
 * hint appended to a failure, passed as `hint`.
 */
export function singleProbeOutcome(res: ProbeResult, hint: string): ProbeOutcome {
  if (res.ok) {
    return {
      title: `Probe passed — ${res.model}`,
      description: `TTFT ${Math.round(res.ttft_ms)} ms · Latency ${formatProbeLatency(res.latency_ms)} · OK`,
    }
  }
  return {
    kind: "error",
    title: `Probe failed — ${res.model}`,
    description: `${probeReason(res)}. ${hint}`,
  }
}

export interface ProbeRunOptions<T> {
  /** Key for the busy state exposed by the hook (`probing[key]`). */
  key: string
  /** Sonner toast id; defaults to `probe-<key>`. */
  toastId?: string
  loadingTitle: string
  loadingDescription: string
  timeoutMs: number
  request: (signal: AbortSignal) => Promise<T>
  onResult: (res: T) => ProbeOutcome
  errorTitle: string
  errorDescription: (reason: string) => string
  reasonFromError?: (e: unknown) => string
}

/**
 * Shared provider/rule probe runner: tracks the busy state per key, shows the
 * delayed loading toast, aborts at the timeout and renders the result toast.
 * Used by the Providers model table and the Routing rules list and hop rows.
 */
export function useProbe() {
  const [probing, setProbing] = React.useState<Record<string, boolean>>({})
  const active = React.useRef<Set<string>>(new Set())

  const runProbe = React.useCallback(async <T,>(opts: ProbeRunOptions<T>) => {
    const { key } = opts
    if (active.current.has(key)) return
    active.current.add(key)
    setProbing((s) => ({ ...s, [key]: true }))
    const toastId = opts.toastId ?? `probe-${key}`
    const ctrl = new AbortController()
    const timer = window.setTimeout(() => ctrl.abort(), opts.timeoutMs)
    const loadingTimer = window.setTimeout(() => {
      toast.loading(opts.loadingTitle, {
        id: toastId,
        description: opts.loadingDescription,
      })
    }, 600)
    try {
      const res = await opts.request(ctrl.signal)
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      const out = opts.onResult(res)
      const duration =
        out.duration ?? (out.kind === "error" ? 8000 : out.kind === "warning" ? 6000 : 4000)
      if (out.kind === "error") {
        toast.error(out.title, { description: out.description, duration })
      } else if (out.kind === "warning") {
        toast.warning(out.title, { description: out.description, duration })
      } else {
        toast.success(out.title, { description: out.description, duration })
      }
    } catch (e) {
      window.clearTimeout(loadingTimer)
      toast.dismiss(toastId)
      const reason = opts.reasonFromError
        ? opts.reasonFromError(e)
        : isAbort(e)
          ? "No response within 30s"
          : e instanceof ApiError
            ? e.message
            : "No response within 30s"
      toast.error(opts.errorTitle, {
        description: opts.errorDescription(reason),
        duration: 8000,
      })
    } finally {
      window.clearTimeout(timer)
      active.current.delete(key)
      setProbing((s) => {
        const next = { ...s }
        delete next[key]
        return next
      })
    }
  }, [])

  return { probing, runProbe }
}
