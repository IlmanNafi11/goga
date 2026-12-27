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
