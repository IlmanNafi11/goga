import { describe, expect, test } from "bun:test"
import {
  cacheModels,
  cachedModels,
  invalidateModels,
  loadModelsBatch,
  loadRuleOptions,
  loadVirtualKeyOptions,
  resetModelCache,
} from "../src/lib/modelsCache"

function model(id: number, providerID: number, name: string) {
  return {
    id,
    provider_id: providerID,
    model: name,
    context_tokens: null,
    input_cost: null,
    output_cost: null,
    cache_read_cost: null,
    cache_write_cost: null,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
  }
}

function countingRequest(paths: string[]) {
  return async (path: string) => {
    paths.push(path)
    if (path === "/providers") {
      return {
        providers: [
          { id: 1, name: "openai" },
          { id: 2, name: "anthropic" },
          { id: 3, name: "local" },
        ],
      }
    }
    if (path.startsWith("/routing-rules")) return { rules: [{ id: 9, identifier: "smart" }] }
    if (path.startsWith("/models?provider_ids=")) {
      const ids = path.split("provider_ids=")[1].split(",")
      return {
        models: ids.flatMap((id) => [
          model(Number(id) * 10, Number(id), `model-${id}-a`),
          model(Number(id) * 10 + 1, Number(id), `model-${id}-b`),
        ]),
      }
    }
    throw new Error(`unexpected path ${path}`)
  }
}

describe("loadVirtualKeyOptions (O36)", () => {
  test("three providers cost one model request, not three", async () => {
    resetModelCache()
    const paths: string[] = []
    const opts = await loadVirtualKeyOptions(countingRequest(paths))

    // providers + routing rules + one O36 batch = 3 requests, of which 1 model
    // request; before O36 the dialog made 5 (1 + 1 + one O14 per provider).
    expect(paths).toHaveLength(3)
    expect(paths.filter((p) => p.startsWith("/models"))).toEqual(["/models?provider_ids=1,2,3"])
    expect(paths).toContain("/providers")
    expect(paths.some((p) => p.includes("/providers/") && p.includes("/models"))).toBe(false)
    expect(opts.providers.map((p) => p.id)).toEqual([1, 2, 3])
    expect(opts.providers[0].models).toEqual(["model-1-a", "model-1-b"])
    expect(opts.rules).toEqual([{ id: 9, identifier: "smart" }])
  })

  test("a second open reads the session cache and only refetches providers and rules", async () => {
    const paths: string[] = []
    await loadVirtualKeyOptions(countingRequest(paths))
    expect(paths.filter((p) => p.startsWith("/models"))).toHaveLength(0)
  })
})

describe("loadModelsBatch", () => {
  test("fetches only the providers that are not cached", async () => {
    resetModelCache()
    cacheModels(1, [model(10, 1, "cached")])
    const paths: string[] = []
    const out = await loadModelsBatch([1, 2], countingRequest(paths))
    expect(paths).toEqual(["/models?provider_ids=2"])
    expect(out[1][0].model).toBe("cached")
    expect(out[2]).toHaveLength(2)
    expect(cachedModels(2)).toHaveLength(2)
  })

  test("a provider with no models is cached as empty and not refetched", async () => {
    resetModelCache()
    const paths: string[] = []
    await loadModelsBatch([4], async (path) => {
      paths.push(path)
      return { models: [] }
    })
    await loadModelsBatch([4], async (path) => {
      paths.push(path)
      return { models: [] }
    })
    expect(paths).toEqual(["/models?provider_ids=4"])
    expect(cachedModels(4)).toEqual([])
  })

  test("invalidateModels drops one provider or all of them", async () => {
    resetModelCache()
    cacheModels(1, [])
    cacheModels(2, [])
    invalidateModels(1)
    expect(cachedModels(1)).toBeUndefined()
    expect(cachedModels(2)).toEqual([])
    invalidateModels()
    expect(cachedModels(2)).toBeUndefined()
  })

  test("no ids means no request", async () => {
    resetModelCache()
    const paths: string[] = []
    expect(await loadModelsBatch([], countingRequest(paths))).toEqual({})
    expect(paths).toEqual([])
  })
})

describe("loadRuleOptions (O36)", () => {
  test("providers and their model names arrive in two requests", async () => {
    resetModelCache()
    const paths: string[] = []
    const opts = await loadRuleOptions(countingRequest(paths))
    expect(paths).toEqual(["/providers", "/models?provider_ids=1,2,3"])
    expect(opts.models[2]).toEqual(["model-2-a", "model-2-b"])
  })
})
