export interface RecommenderParams {
  hybrid_alpha: number;
  ucb_c: number;
  ucb_gamma: number;
  ucb_warm_threshold: number;
  stats_refresh_seconds: number;
  engine_version?: 'v1' | 'v2';
  w_emb?: number;
  w_aff?: number;
  w_pop?: number;
  beta_hist_floor?: number;
  aff_cat_weight?: number;
  aff_token_weight?: number;
  aff_price_weight?: number;
  half_life_hours?: number;
  fatigue_max?: number;
  fatigue_k?: number;
  explore_ratio?: number;
  max_consecutive_category?: number;
}

export interface FeedParams {
  post_gap: number;
}

export interface RecommenderConfig {
  id: string;
  version: string;
  status: 'active' | 'draft' | 'archived';
  recommendation: RecommenderParams;
  feed: FeedParams;
  change_reason?: string;
  created_at: string;
  created_by: string;
  updated_at?: string;
  updated_by?: string;
}

export interface WeightsManifest {
  version: string;
  weights_version: string;
  trained_on?: string;
  trained_at?: string;
  git_sha?: string;
}

export interface FlutterWeightsBundle {
  manifest: WeightsManifest;
  values: Record<string, number>;
  updated_at?: string;
  updated_by?: string;
}

export interface AuditLog {
  id: string;
  action: string;
  config_id: string;
  previous_config_id?: string;
  actor_uid: string;
  actor_email: string;
  timestamp: string;
  change_reason: string;
  diff?: Record<string, { before: unknown; after: unknown }>;
}

export interface AdminUser {
  uid: string;
  email: string | null;
  displayName: string | null;
  photoURL: string | null;
  isAdmin: boolean;
  token?: string;
}

export interface ApiResponse<T> {
  data?: T;
  error?: string;
  status: number;
}

export interface DiffEntry {
  key: string;
  label: string;
  category?: string;
  before: number | string;
  after: number | string;
  unit?: string;
}

export type MerchMode = 'boost' | 'slot_quota' | 'pin' | 'block';

export interface MerchTarget {
  tokens?: string[];
  categories?: string[];
  product_ids?: string[];
  price_min?: number | null;
  price_max?: number | null;
}

export interface MerchAction {
  mode: MerchMode;
  multiplier: number;
  additive: number;
  quota_every_n?: number;
}

export interface MerchandisingRule {
  id: string;
  name: string;
  active: boolean;
  priority: number;
  starts_at?: string | null;
  ends_at?: string | null;
  target: MerchTarget;
  action: MerchAction;
  created_at?: string;
  created_by?: string;
  updated_at?: string;
  updated_by?: string;
  change_reason?: string;
}

export interface MerchRuleWithStats extends MerchandisingRule {
  matched_count: number;
}

export interface MerchPreviewItem {
  product_id: string;
  name: string;
  category: string;
  rank_baseline: number;
  rank_with_rule: number;
  rank_delta: number;
  score_baseline: number;
  score_with_rule: number;
  multiplier: number;
  additive: number;
  blocked: boolean;
}

export interface MerchPreviewResponse {
  client_id: string;
  matched_count?: number;
  baseline: Array<{
    rank: number;
    product_id: string;
    name: string;
    score: number;
    category?: string;
  }>;
  with_rule: MerchPreviewItem[];
}

export interface PilotTopProduct {
  product_id: string;
  name: string;
  category: string;
  impressions: number;
  likes: number;
  clickouts: number;
  positive_signals: number;
  ctr: number;
}

export interface PilotMetricsResponse {
  sampled_events: number;
  unique_users: number;
  unique_categories: number;
  impressions: number;
  likes: number;
  bookmarks: number;
  clickouts: number;
  skips: number;
  dwells: number;
  clickout_ctr: number;
  engagement_rate: number;
  skip_rate: number;
  top_products: PilotTopProduct[];
  generated_at: string;
}

export interface MockPostSummary {
  id: string;
  product_id: string;
  author_label: string;
  caption: string;
  status: string;
  like_count: number;
  image_url?: string;
  published_at?: string;
}

export interface MockPostsResponse {
  total: number;
  published: number;
  hidden: number;
  posts: MockPostSummary[];
}

export interface IntegrationLogEntry {
  timestamp: string;
  stage: 'entra_id_token' | 'apim_proxy' | 'health_probe' | string;
  method?: string;
  path?: string;
  status_code?: number;
  error_code?: string;
  message: string;
  latency_ms?: number;
  ok: boolean;
}

export interface IntegrationsDiagnosticsResponse {
  generated_at: string;
  besearch: {
    configured: boolean;
    base_url?: string;
    tenant_id?: string;
    client_id?: string;
    has_cached_token?: boolean;
    token_expires_at?: string;
    circuit_open?: boolean;
    circuit_open_until?: string;
    consecutive_errors?: number;
    recent_logs: IntegrationLogEntry[];
  };
  vtex: {
    configured: boolean;
    host?: string;
    filter_stock: boolean;
  };
  runtime: {
    engine_version: string;
    total_products: number;
    cached_profiles: number;
    active_merch_rules: number;
    stats_age: string;
  };
}

export interface BesearchProbeResponse {
  probed_at: string;
  configured: boolean;
  entra_id_ok: boolean;
  entra_id_code?: string;
  entra_id_error?: string;
  entra_id_latency_ms: number;
  apim_ok: boolean;
  apim_status?: number;
  apim_error?: string;
  apim_body?: unknown;
  apim_latency_ms: number;
  recent_logs: IntegrationLogEntry[];
}
