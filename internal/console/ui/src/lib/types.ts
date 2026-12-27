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
  /** Present when the request matched a routing rule (ADR-9). */
  routing_rule_id?: number | null
  /** Concrete provider model that answered (ADR-9); null when no hop answered. */
  resolved_model?: string | null
  /** Peer socket IP; null for rows written before schema v7 (ADR-11). */
  client_ip: string | null
  /** ms from request start to the provider's first byte; null when no upstream answered (ADR-11). */
  ttft_ms: number | null
  /** Display names resolved at read time; "" when the target was deleted (ADR-11). */
  provider_name: string
  virtual_key_name: string
  rule_identifier: string
}

/** O12: Dashboard 24-hour aggregate (contracts.md). */
export interface DashboardMetrics {
  total_requests: number
  success_requests: number
  errors: number
  avg_latency_ms: number
  p95_latency_ms: number
  total_tokens: number
  prompt_tokens: number
  completion_tokens: number
  previous_total_requests: number
  previous_success_requests: number
  previous_avg_latency_ms: number
  previous_total_tokens: number
  recent: LogRow[]
}

/** O32: count of request_log rows in one time window. */
export interface LogsSummary {
  total_requests: number
  from: string
  to: string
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

/** Virtual keys (contracts.md O26-O30, ADR-10). */
export interface VirtualKeyScopeProviderView {
  provider_id: number
  provider_name: string
  provider_missing: boolean
  models: string[]
}

export interface VirtualKeyScopeModelView {
  provider_id: number
  provider_name: string
  provider_missing: boolean
  model: string
}

export interface VirtualKeyScopeRuleView {
  id: number
  identifier: string
}

export interface VirtualKeyScopeView {
  providers: VirtualKeyScopeProviderView[]
  models: VirtualKeyScopeModelView[]
  routing_rules: VirtualKeyScopeRuleView[]
}

export interface VirtualKeyLimitsView {
  max_tokens: number | null
  max_tokens_period: string | null
  max_requests: number | null
  max_requests_period: string | null
  max_ips: number | null
  max_ips_period: string | null
}

export interface VirtualKeyView {
  id: number
  user_id: number
  name: string
  api_key_prefix: string
  status: "active" | "revoked"
  expires_at: string | null
  revoked_at: string | null
  scope: VirtualKeyScopeView
  limits: VirtualKeyLimitsView
  allowed_ips: string[]
  created_at: string
  updated_at: string
}

export interface VirtualKeysPage {
  virtual_keys: VirtualKeyView[]
  total: number
  page: number
  page_size: number
}

export interface VirtualKeyScopeInput {
  provider_models: { provider_id: number; model: string }[]
  routing_rules: number[]
}

export type VirtualKeyLimitsInput = VirtualKeyLimitsView

export interface IssuedVirtualKey {
  id: number
  user_id: number
  name: string
  api_key: string
  api_key_prefix: string
  expires_at: string | null
  scope: VirtualKeyScopeView
  limits: VirtualKeyLimitsView
  allowed_ips: string[]
  created_at: string
}
