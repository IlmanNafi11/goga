/** Shared wire types for the Goga admin API (contracts.md O5-O8). */

export interface LogRow {
  request_id: string
  user_id: number
  api_key_id: number
  provider_id: number | null
  connection_id: number | null
  endpoint: string
  model: string
  status: number
  error_code: string
  attempts: number
  prompt_tokens: number | null
  completion_tokens: number | null
  latency_ms: number
  user_agent: string | null
  started_at: string
}

export interface UserRow {
  id: number
  email: string
  name: string | null
  is_active: boolean
  created_at: string
  updated_at: string
}

export interface APIKeyView {
  id: number
  user_id: number
  api_key_prefix: string
  status: "active" | "revoked"
  expires_at: string
  revoked_at: string | null
  created_at: string
}

export interface IssuedAPIKey {
  id: number
  user_id: number
  api_key: string
  api_key_prefix: string
  expires_at: string
}

export interface ConnectionView {
  id: number
  api_key_prefix: string
  enabled: boolean
  weight: number
}

export interface ProviderView {
  id: number
  name: string
  base_url: string
  enabled: boolean
  connections: ConnectionView[]
  created_at: string
  updated_at: string
}

export interface ModelView {
  id: number
  provider_id: number
  model: string
  context_tokens: number | null
  input_cost: number | null
  output_cost: number | null
  cache_read_cost: number | null
  cache_write_cost: number | null
  created_at: string
  updated_at: string
}

export interface ModelsPage {
  models: ModelView[]
  total: number
  page: number
  page_size: number
}

export interface ProbeResult {
  ok: boolean
  model: string
  ttft_ms: number
  latency_ms: number
  http_status: number
  error_code: string
  message: string
}

/** One hop of a routing rule (contracts.md O19-O22). */
export interface RoutingRuleHopView {
  provider_id: number
  provider_name: string
  provider_missing: boolean
  model: string
}

export interface RoutingRuleView {
  id: number
  identifier: string
  target: RoutingRuleHopView
  fallbacks: RoutingRuleHopView[]
  created_at: string
  updated_at: string
}

export interface RoutingRulesPage {
  rules: RoutingRuleView[]
  total: number
  page: number
  page_size: number
}

/** One hop's outcome inside a rule probe (contracts.md O24). */
export interface RuleProbeHop {
  hop: number
  role: "target" | "fallback"
  provider_id: number
  provider_name: string
  model: string
  ok: boolean
  ttft_ms: number
  latency_ms: number
  http_status: number
  error_code: string
  message: string
}

export interface RuleProbeAnswered {
  hop: number
  role: "target" | "fallback"
  provider_id: number
  provider_name: string
  model: string
}

export interface RuleProbeResult {
  ok: boolean
  rule_id: number
  identifier: string
  answered: RuleProbeAnswered | null
  hops: RuleProbeHop[]
}
