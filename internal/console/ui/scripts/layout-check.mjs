import { createServer } from "node:http"
import { readFile } from "node:fs/promises"
import { dirname, join, resolve } from "node:path"
import { fileURLToPath } from "node:url"
import { chromium } from "playwright-core"

// Browser layout check for the admin console (Routing v11 / I4).
// Serves the built bundle from internal/console/static with deterministic
// stub API responses, then measures the shell at the viewports recorded in
// tasks/plan.md. --report prints measurements and exits 0 even on violations;
// strict mode exits 1 with one line per violation.
const HERE = dirname(fileURLToPath(import.meta.url))
const ROOT = resolve(HERE, "../../../../")
const STATIC = join(ROOT, "internal/console/static")
const INDEX = join(STATIC, "index.html")

const REPORT = process.argv.includes("--report")
const VIEWPORTS = [
  { width: 1920, height: 927 },
  { width: 1440, height: 900 },
  { width: 1280, height: 900 },
  { width: 1024, height: 768 },
  { width: 768, height: 1024 },
  { width: 390, height: 844 },
  { width: 320, height: 640 },
]
const ROUTES = ["/", "/logs", "/routing-rules", "/virtual-keys", "/providers"]

const PROVIDERS = {
  providers: [
    { id: 1, name: "openai-prod", base_url: "https://api.openai.com/v1", enabled: true, connections: [{ id: 1, api_key_prefix: "sk-prod-", enabled: true, weight: 10 }] },
  ],
}
const MODELS = { models: [{ id: 1, provider_id: 1, model: "gpt-4o", context_tokens: 128000, input_cost: 2.5, output_cost: 10, cache_read_cost: 1.25, cache_write_cost: null, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z" }], total: 1, page: 1, page_size: 10 }
const DASHBOARD = {
  total_requests: 12, success_requests: 11, errors: 1, avg_latency_ms: 400, p95_latency_ms: 900,
  total_tokens: 1000, prompt_tokens: 800, completion_tokens: 200,
  previous_total_requests: 10, previous_success_requests: 9, previous_avg_latency_ms: 380,
  previous_total_tokens: 900, recent: [],
}
const LOGS_PAGE = { rows: [], next_cursor: null }
const LOGS_SUMMARY = { total_requests: 0, from: "2026-01-01T00:00:00Z", to: "2026-01-02T00:00:00Z" }

const CONTENT_TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".woff2": "font/woff2",
  ".svg": "image/svg+xml",
}

function json(res, value) {
  const body = JSON.stringify(value)
  res.writeHead(200, { "Content-Type": "application/json", "Content-Length": Buffer.byteLength(body) })
  res.end(body)
}

async function startServer() {
  const server = createServer(async (req, res) => {
    const url = new URL(req.url ?? "/", "http://localhost")
    const path = url.pathname
    if (path === "/admin/api/me") return json(res, { id: 1, email: "admin@example.com" })
    if (path === "/admin/api/providers") return json(res, PROVIDERS)
    if (path === "/admin/api/providers/1") return json(res, PROVIDERS.providers[0])
    if (path === "/admin/api/providers/1/models") return json(res, MODELS)
    if (path === "/admin/api/models") return json(res, { models: MODELS.models })
    if (path === "/admin/api/dashboard") return json(res, DASHBOARD)
    if (path === "/admin/api/logs") return json(res, LOGS_PAGE)
    if (path === "/admin/api/logs/summary") return json(res, LOGS_SUMMARY)
    if (path === "/admin/api/routing-rules") return json(res, { rules: [], total: 0, page: 1, page_size: 10 })
    if (path === "/admin/api/virtual-keys") return json(res, { virtual_keys: [], total: 0, page: 1, page_size: 10 })
    if (path.startsWith("/admin/static/")) {
      const rel = path.slice("/admin/static/".length).replace(/^\/+/, "")
      const file = join(STATIC, rel)
      if (!file.startsWith(STATIC + "/")) { res.writeHead(404); res.end(); return }
      try {
        const body = await readFile(file)
        const ext = file.slice(file.lastIndexOf("."))
        res.writeHead(200, { "Content-Type": CONTENT_TYPES[ext] ?? "application/octet-stream" })
        res.end(body)
      } catch { res.writeHead(404); res.end() }
      return
    }
    if (path.startsWith("/admin")) {
      const body = await readFile(INDEX)
      res.writeHead(200, { "Content-Type": "text/html; charset=utf-8" })
      res.end(body)
      return
    }
    res.writeHead(404); res.end()
  })
  await new Promise((ok) => server.listen(0, "127.0.0.1", ok))
  return { server, base: `http://127.0.0.1:${server.address().port}` }
}

const box = (page, selector) => page.locator(selector).evaluate((el) => {
  const r = el.getBoundingClientRect()
  return { x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height), right: Math.round(r.right) }
})

async function main() {
  const chrome = process.env.CHROME_PATH || "/usr/bin/chromium"
  const { server, base } = await startServer()
  const browser = await chromium.launch({
    executablePath: chrome,
    headless: true,
    args: ["--no-sandbox", "--disable-dev-shm-usage", "--disable-gpu"],
  })
  const violations = []
  try {
    for (const viewport of VIEWPORTS) {
      const context = await browser.newContext({
        viewport,
        reducedMotion: "reduce",
        colorScheme: "light",
      })
      await context.addInitScript(() => {
        document.documentElement.style.setProperty("--motion-reduce", "0s")
        const style = document.createElement("style")
        style.textContent = "*,*::before,*::after{animation-duration:0s!important;transition-duration:0s!important;scroll-behavior:auto!important}"
        document.head.appendChild(style)
      })
      for (const route of ROUTES) {
        const page = await context.newPage()
        await page.goto(base + "/admin" + route, { waitUntil: "networkidle" })
        await page.waitForSelector("main#main", { timeout: 10_000 })
        const main = await box(page, "main#main")
        const aside = await box(page, 'aside[aria-label="Primary"]')
        const overflowInfo = await page.evaluate(() => {
          const overflow = document.body.scrollWidth - window.innerWidth
          const culprits = []
          if (overflow > 1) {
            for (const el of document.querySelectorAll("body *")) {
              const r = el.getBoundingClientRect()
              if (r.right > window.innerWidth + 1) {
                culprits.push({ tag: el.tagName.toLowerCase(), cls: String(el.className).slice(0, 80), right: Math.round(r.right), width: Math.round(r.width) })
              }
            }
          }
          return { overflow, culprits: culprits.slice(0, 5) }
        })
        const overflow = overflowInfo.overflow
        const wide = viewport.width >= 1280
        const label = `${viewport.width}x${viewport.height} ${route || "/"}`
        if (REPORT) {
          console.log(`${label}: main.x=${main.x} main.width=${main.width} main.right=${main.right} aside.right=${aside.right} overflow=${overflow}`)
          if (route === "/providers") {
            const subnav = await box(page, 'nav[aria-label="Providers"]')
            const detail = await box(page, 'section[aria-label="Provider detail"]')
            console.log(`${label}: subnav.x=${subnav.x} subnav.width=${subnav.width} subnav.height=${subnav.height} detail.x=${detail.x} detail.right=${detail.right}`)
          }
        }
        if (overflow > 1) violations.push(`${label}: horizontal overflow ${overflow}px ${JSON.stringify(overflowInfo.culprits)}`)
        if (wide && main.right < viewport.width - 32) violations.push(`${label}: content not filling remaining width (main.right=${main.right})`)
        if (wide && main.x !== aside.right) violations.push(`${label}: content not flush with primary sidebar (main.x=${main.x}, aside.right=${aside.right})`)
        if (route === "/providers" && wide) {
          const subnav = await box(page, 'nav[aria-label="Providers"]')
          const detail = await box(page, 'section[aria-label="Provider detail"]')
          if (subnav.x !== aside.right) violations.push(`${label}: provider sub-nav not flush with the primary sidebar (subnav.x=${subnav.x}, aside.right=${aside.right})`)
          if (subnav.width !== 260) violations.push(`${label}: provider sub-nav width ${subnav.width}, want 260`)
          if (subnav.height !== viewport.height) violations.push(`${label}: provider sub-nav height ${subnav.height}, want ${viewport.height}`)
          const detailPad = await page.locator('section[aria-label="Provider detail"]').evaluate((el) => parseFloat(getComputedStyle(el).paddingLeft))
          if (detailPad < 32) violations.push(`${label}: provider detail padding ${detailPad}, want >= 32`)
        }
        if (viewport.width === 768 && aside.width !== 64) violations.push(`${label}: sidebar rail width ${aside.width}, want 64`)
        await page.close()
      }
      await context.close()
    }
  } finally {
    await browser.close()
    server.close()
  }
  if (REPORT) return
  for (const v of violations) console.log(`FAIL: ${v}`)
  if (violations.length) process.exitCode = 1
  else console.log("ui-layout-check: OK")
}

main().catch((err) => {
  console.error("ui-layout-check: prereq/check failed:", err?.message ?? err)
  process.exitCode = 1
})
