import { describe, expect, test } from "bun:test"
import {
  formatContext,
  formatLatency,
  formatLimitsSummary,
  formatProbeLatency,
} from "../src/lib/format"

describe("formatLatency", () => {
  test("sub-second is whole ms, seconds keep one decimal by default", () => {
    expect(formatLatency(0)).toBe("0 ms")
    expect(formatLatency(999.4)).toBe("999 ms")
    expect(formatLatency(1000)).toBe("1.0 s")
    expect(formatLatency(1240)).toBe("1.2 s")
  })

  test("precision is a parameter", () => {
    expect(formatLatency(1240, 2)).toBe("1.24 s")
  })
})

describe("formatProbeLatency", () => {
  test("probe toast keeps two decimals (specs/providers.md)", () => {
    expect(formatProbeLatency(900)).toBe("900 ms")
    expect(formatProbeLatency(1240)).toBe("1.24 s")
    expect(formatProbeLatency(1240)).toBe(formatLatency(1240, 2))
  })
})

describe("formatContext / formatLimitsSummary share the compact magnitude", () => {
  test("context window", () => {
    expect(formatContext(null)).toBe("-")
    expect(formatContext(128000)).toBe("128K")
    expect(formatContext(1000000)).toBe("1M")
    expect(formatContext(250)).toBe("250")
  })

  test("rate limit tokens use the same compact form", () => {
    const limits = {
      max_tokens: 1000000,
      max_tokens_period: "1m",
      max_requests: 120,
      max_requests_period: "1m",
      max_ips: null,
      max_ips_period: null,
    }
    expect(formatLimitsSummary(limits)).toBe("1M tok/min · 120 req/min")
    expect(formatLimitsSummary({ ...limits, max_tokens: 128000 })).toBe(
      "128K tok/min · 120 req/min",
    )
    expect(formatLimitsSummary({ ...limits, max_tokens: null, max_tokens_period: null })).toBe(
      "120 req/min",
    )
  })
})
