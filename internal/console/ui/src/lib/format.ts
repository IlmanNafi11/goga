// Number/date formatting shared by Dashboard and Logs, per specs/dashboard.md
// and specs/logs.md. Times render in the browser's local time zone;
// timestamps are "Mon DD, HH.MM.SS" (24h with dots).

const MONTHS = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"]
const pad2 = (n: number) => String(n).padStart(2, "0")

/**
 * Local time as "Dec 26, 03.15.02", or "Dec 26, 03.15" with
 * `seconds: false` (Routing rules table).
 */
export function formatTime(
  iso: string | undefined | null,
  opts: { seconds?: boolean } = {},
): string {
  if (!iso) return "-"
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return "-"
  const base = `${MONTHS[d.getMonth()]} ${pad2(d.getDate())}, ${pad2(d.getHours())}.${pad2(d.getMinutes())}`
  return opts.seconds === false ? base : `${base}.${pad2(d.getSeconds())}`
}

export const formatNumber = new Intl.NumberFormat("en-US").format

export function formatLatency(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(1)} s`
}

/** 0 -> "0", 9999 -> "9,999", 12,400 -> "12.4K", 4,210,000 -> "4.21M". */
export function formatTokens(n: number): string {
  if (n < 10_000) return formatNumber(n)
  if (n < 1_000_000) return `${(n / 1000).toFixed(1)}K`
  return `${(n / 1_000_000).toFixed(2)}M`
}

/** Success rate as one decimal + "%", or null when there are no requests. */
export function formatSuccessRate(success: number, total: number): string | null {
  if (total <= 0) return null
  return `${((success / total) * 100).toFixed(1)}%`
}

/**
 * Change against yesterday's 24 h window: "+18% vs yesterday",
 * "−6% vs yesterday" (sign + ASCII digits), or "No data for yesterday" when
 * the previous window had no requests.
 */
export function formatPctDelta(now: number, prev: number): string {
  if (prev <= 0) return "No data for yesterday"
  const pct = Math.round(((now - prev) / prev) * 100)
  if (pct > 0) return `+${pct}% vs yesterday`
  if (pct < 0) return `−${Math.abs(pct)}% vs yesterday`
  return "0% vs yesterday"
}

/** Local clock "HH.MM.SS" (24h with dots), used by the Dashboard "updated" caption. */
export function formatClock(date: Date): string {
  return `${pad2(date.getHours())}.${pad2(date.getMinutes())}.${pad2(date.getSeconds())}`
}

/** TTFT display: "<n> ms" when known, "-" when the row has no first-byte time. */
export function formatTtft(ms: number | null | undefined): string {
  if (ms === null || ms === undefined) return "-"
  return `${Math.round(ms)} ms`
}

export type LogRange = "1h" | "24h" | "7d" | "30d" | "custom"

/** Human window label for a Logs time-range selection. */
export function rangeLabel(range: LogRange): string {
  switch (range) {
    case "1h":
      return "last hour"
    case "24h":
      return "last 24 hours"
    case "7d":
      return "last 7 days"
    case "30d":
      return "last 30 days"
    case "custom":
      return "custom range"
    default: {
      const _exhaustive: never = range
      return _exhaustive
    }
  }
}

/** Request kind chip text derived from the logged endpoint. */
export function requestType(endpoint: string): string {
  if (endpoint.includes("/chat/completions")) return "Chat"
  if (endpoint.includes("/models")) return "List models"
  if (endpoint.includes("/embeddings")) return "Embeddings"
  return endpoint || "-"
}

/** Context window in compact form: 128000 -> "128K", 1000000 -> "1M", null -> "-". */
export function formatContext(n: number | null | undefined): string {
  if (n === null || n === undefined) return "-"
  if (n >= 1_000_000) {
    const v = n / 1_000_000
    return (Number.isInteger(v) ? String(v) : v.toFixed(1).replace(/\.0$/, "")) + "M"
  }
  if (n >= 1_000) {
    const v = n / 1_000
    return (Number.isInteger(v) ? String(v) : v.toFixed(1).replace(/\.0$/, "")) + "K"
  }
  return String(n)
}

/**
 * Model cost as "$<value>/M" with at least 2 and at most 6 decimals, or "-"
 * when NULL. 0 is a real value ("$0.00/M").
 */
export function formatModelCost(cost: number | null | undefined): string {
  if (cost === null || cost === undefined) return "-"
  if (cost === 0) return "$0.00/M"
  const fixed = cost.toFixed(6).replace(/0+$/, "")
  const [whole, frac = ""] = fixed.split(".")
  const withMin = frac.length < 2 ? frac.padEnd(2, "0") : frac
  return `$${whole}.${withMin}/M`
}

/**
 * Probe latency text: sub-second as "<n> ms", otherwise seconds with two
 * decimals ("1.24 s"), matching the probe toast copy in specs/providers.md.
 */
export function formatProbeLatency(ms: number): string {
  if (ms < 1000) return `${Math.round(ms)} ms`
  return `${(ms / 1000).toFixed(2)} s`
}

/** Reset-period codes (contracts O26-O29) in display order. */
export const RESET_PERIODS: { code: string; label: string; short: string }[] = [
  { code: "1m", label: "Every minute", short: "min" },
  { code: "5m", label: "Every 5 minutes", short: "5 min" },
  { code: "15m", label: "Every 15 minutes", short: "15 min" },
  { code: "30m", label: "Every 30 minutes", short: "30 min" },
  { code: "1h", label: "Hourly", short: "hr" },
  { code: "6h", label: "Every 6 hours", short: "6 hr" },
  { code: "1d", label: "Daily", short: "day" },
  { code: "7d", label: "Weekly", short: "wk" },
  { code: "30d", label: "Monthly", short: "mo" },
]

/** Full reset-period label for a period code ("1m" -> "Every minute"). */
export function formatResetPeriod(code: string | null | undefined): string {
  if (!code) return "—"
  return RESET_PERIODS.find((p) => p.code === code)?.label ?? code
}

function resetPeriodShort(code: string | null | undefined): string {
  if (!code) return ""
  return RESET_PERIODS.find((p) => p.code === code)?.short ?? code
}

/** Masked key display: the stored 12-char prefix plus an ellipsis; never the secret. */
export function maskedKey(prefix: string | null | undefined): string {
  if (!prefix) return "-"
  return `${prefix}…`
}

/** "2 providers · 5 models · 1 rule" style summary from the O26 scope view. */
export function formatScopeSummary(scope: {
  providers: { models: string[] }[]
  models: { model: string }[]
  routing_rules: { identifier: string }[]
}): string {
  const providers = scope.providers.filter((p) => p.models.length > 0).length
  const models = scope.models.length
  const rules = scope.routing_rules.length
  if (providers === 0 && models === 0 && rules === 0) return "-"
  const parts: string[] = []
  if (providers > 0) parts.push(`${providers} provider${providers === 1 ? "" : "s"}`)
  if (models > 0) parts.push(`${models} model${models === 1 ? "" : "s"}`)
  if (rules > 0) parts.push(`${rules} rule${rules === 1 ? "" : "s"}`)
  return parts.join(" · ")
}

function compactCount(n: number, suffix: string): string {
  if (n >= 1_000_000) {
    const v = n / 1_000_000
    return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, "")}M ${suffix}`
  }
  if (n >= 1_000) {
    const v = n / 1_000
    return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, "")}K ${suffix}`
  }
  return `${n} ${suffix}`
}

/**
 * "1M tok/min · 120 req/min · 5 IPs/hr" style rate-limit summary, or "-" when
 * every limit is unlimited (null).
 */
export function formatLimitsSummary(limits: {
  max_tokens: number | null
  max_tokens_period: string | null
  max_requests: number | null
  max_requests_period: string | null
  max_ips: number | null
  max_ips_period: string | null
}): string {
  const parts: string[] = []
  if (limits.max_tokens !== null && limits.max_tokens !== undefined) {
    parts.push(`${compactCount(limits.max_tokens, "tok")}/${resetPeriodShort(limits.max_tokens_period)}`)
  }
  if (limits.max_requests !== null && limits.max_requests !== undefined) {
    parts.push(`${limits.max_requests} req/${resetPeriodShort(limits.max_requests_period)}`)
  }
  if (limits.max_ips !== null && limits.max_ips !== undefined) {
    parts.push(`${limits.max_ips} IP${limits.max_ips === 1 ? "" : "s"}/${resetPeriodShort(limits.max_ips_period)}`)
  }
  return parts.length > 0 ? parts.join(" · ") : "-"
}

export interface ExpiryDisplay {
  text: string
  caption: string | null
  expired: boolean
}

/** Expiry column display: null -> Never; future -> date + "In Nd"; past -> Expired. */
export function formatExpiry(iso: string | null | undefined, now: number = Date.now()): ExpiryDisplay {
  if (!iso) return { text: "Never", caption: null, expired: false }
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return { text: "-", caption: null, expired: false }
  const dateText = `${MONTHS[d.getMonth()]} ${pad2(d.getDate())}, ${d.getFullYear()}`
  const diff = d.getTime() - now
  if (diff <= 0) return { text: dateText, caption: null, expired: true }
  const days = Math.floor(diff / 86_400_000)
  if (days >= 1) return { text: dateText, caption: `In ${days}d`, expired: false }
  const hours = Math.max(1, Math.floor(diff / 3_600_000))
  return { text: dateText, caption: `In ${hours}h`, expired: false }
}
