// Session cache for provider models (O36 batch endpoint, plan v16 K6). One
// request loads the model list of every provider, and every dialog/page that
// needs a model dropdown reads the same cache instead of one O14 request per
// provider.

import { api } from "./api"
import type { ModelView, ProviderView, RoutingRuleView } from "./types"

/** The subset of api() a cache load needs; injectable so tests can count calls. */
export type Request = (path: string) => Promise<unknown>

const cache = new Map<number, ModelView[]>()

/** Test hook: drops every cached model list. */
export function resetModelCache() {
  cache.clear()
}

/** Drops one provider's cached models, or all of them when no id is given. */
export function invalidateModels(providerId?: number) {
  if (providerId === undefined) cache.clear()
  else cache.delete(providerId)
}

export function cachedModels(providerId: number): ModelView[] | undefined {
  return cache.get(providerId)
}

export function cacheModels(providerId: number, models: ModelView[]) {
  cache.set(providerId, models)
}

export function modelNames(models: ModelView[]): string[] {
  return models.map((m) => m.model)
}

/** Loads the model lists of ids that are not cached yet in one O36 request. */
export async function loadModelsBatch(
  ids: number[],
  request: Request = api,
): Promise<Record<number, ModelView[]>> {
  const missing = [...new Set(ids)].filter((id) => Number.isFinite(id) && id > 0 && !cache.has(id))
  if (missing.length > 0) {
    const out = (await request(`/models?provider_ids=${missing.join(",")}`)) as {
      models?: ModelView[]
    }
    const grouped = new Map<number, ModelView[]>()
    for (const m of out.models ?? []) {
      const list = grouped.get(m.provider_id) ?? []
      list.push(m)
      grouped.set(m.provider_id, list)
    }
    for (const id of missing) cache.set(id, grouped.get(id) ?? [])
  }
  const result: Record<number, ModelView[]> = {}
  for (const id of ids) result[id] = cache.get(id) ?? []
  return result
}

export type VirtualKeyOptions = {
  providers: Array<{ id: number; name: string; models: string[] }>
  rules: Array<{ id: number; identifier: string }>
}

/** O27/O29 dialog options: providers with their models, plus routing rules. */
export async function loadVirtualKeyOptions(request: Request = api): Promise<VirtualKeyOptions> {
  const [provRes, ruleRes] = await Promise.all([
    request("/providers") as Promise<{ providers?: ProviderView[] }>,
    request("/routing-rules?page=1&page_size=100") as Promise<{ rules?: RoutingRuleView[] }>,
  ])
  const list = provRes.providers ?? []
  const models = await loadModelsBatch(
    list.map((p) => p.id),
    request,
  )
  return {
    providers: list.map((p) => ({
      id: p.id,
      name: p.name,
      models: modelNames(models[p.id] ?? []),
    })),
    rules: (ruleRes.rules ?? []).map((r) => ({ id: r.id, identifier: r.identifier })),
  }
}

/** R2/R3 dialog options: providers and the model names of each. */
export async function loadRuleOptions(
  request: Request = api,
): Promise<{ providers: ProviderView[]; models: Record<number, string[]> }> {
  const provRes = (await request("/providers")) as { providers?: ProviderView[] }
  const list = provRes.providers ?? []
  const models = await loadModelsBatch(
    list.map((p) => p.id),
    request,
  )
  const names: Record<number, string[]> = {}
  for (const p of list) names[p.id] = modelNames(models[p.id] ?? [])
  return { providers: list, models: names }
}
