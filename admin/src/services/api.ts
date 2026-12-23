import type { 
  RecommenderConfig, 
  FlutterWeightsBundle, 
  AuditLog, 
  ApiResponse,
  MerchandisingRule,
  MerchRuleWithStats,
  MerchPreviewResponse,
  PilotMetricsResponse,
  MockPostsResponse,
  IntegrationsDiagnosticsResponse,
  BesearchProbeResponse
} from '../types';

export const API_BASE_URL = 
  import.meta.env.VITE_API_BASE_URL || 'http://localhost:8080';

async function request<T>(
  endpoint: string, 
  options: {
    method?: string;
    token?: string | null;
    body?: unknown;
    headers?: Record<string, string>;
  } = {}
): Promise<ApiResponse<T>> {
  const url = `${API_BASE_URL}${endpoint}`;
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    ...(options.headers || {}),
  };

  if (options.token) {
    headers['Authorization'] = `Bearer ${options.token}`;
  }

  // Support local dev override token if defined in localStorage
  const devToken = localStorage.getItem('bemoltok_dev_admin_token');
  if (devToken && !headers['Authorization']) {
    headers['X-Admin-Token'] = devToken;
  }

  try {
    const res = await fetch(url, {
      method: options.method || 'GET',
      headers,
      body: options.body ? JSON.stringify(options.body) : undefined,
    });

    if (res.status === 204) {
      return { status: 204 };
    }

    const contentType = res.headers.get('content-type') || '';
    let data: T | undefined = undefined;
    let error: string | undefined = undefined;

    if (contentType.includes('application/json')) {
      const json = await res.json();
      if (!res.ok) {
        error = json.error || json.message || `Erro ${res.status}`;
      } else {
        data = json as T;
      }
    } else {
      const text = await res.text();
      if (!res.ok) {
        error = text || `Erro ${res.status}`;
      }
    }

    return { data, error, status: res.status };
  } catch (err) {
    const message = err instanceof Error ? err.message : 'Falha na conexão com o servidor';
    return {
      error: `Não foi possível conectar ao backend em ${API_BASE_URL}: ${message}`,
      status: 0,
    };
  }
}

export const api = {
  // Public endpoints
  async checkHealth(): Promise<{ ok: boolean; latencyMs: number }> {
    const start = performance.now();
    try {
      const res = await fetch(`${API_BASE_URL}/config/recommender`, { method: 'GET' });
      const latencyMs = Math.round(performance.now() - start);
      return { ok: res.ok, latencyMs };
    } catch {
      return { ok: false, latencyMs: 0 };
    }
  },

  async getPublicRecommenderConfig() {
    return request<RecommenderConfig>('/config/recommender');
  },

  async getPublicWeights() {
    return request<FlutterWeightsBundle>('/config/weights');
  },

  // Admin OTP Auth (corporate @bemol.com.br without password)
  async requestAdminOtp(email: string) {
    return request<void>('/admin/auth/request-code', {
      method: 'POST',
      body: { email: email.trim().toLowerCase() },
    });
  },

  async verifyAdminOtp(email: string, code: string) {
    return request<{ custom_token: string }>('/admin/auth/verify-code', {
      method: 'POST',
      body: {
        email: email.trim().toLowerCase(),
        code: code.trim(),
      },
    });
  },

  // Admin Auth Verification
  async checkAdminAccess(token: string): Promise<boolean> {
    const res = await request<RecommenderConfig[]>('/admin/recommender/configs', { token });
    return res.status === 200;
  },

  // Recommender Admin API
  async listRecommenderConfigs(token: string) {
    return request<RecommenderConfig[]>('/admin/recommender/configs', { token });
  },

  async getRecommenderConfig(token: string, id: string) {
    return request<RecommenderConfig>(`/admin/recommender/configs/${id}`, { token });
  },

  async createRecommenderConfigDraft(token: string, config: Partial<RecommenderConfig>) {
    return request<RecommenderConfig>('/admin/recommender/configs', {
      method: 'POST',
      token,
      body: config,
    });
  },

  async updateRecommenderDraft(token: string, id: string, config: Partial<RecommenderConfig>) {
    return request<RecommenderConfig>(`/admin/recommender/configs/${id}`, {
      method: 'PUT',
      token,
      body: config,
    });
  },

  async activateRecommenderConfig(token: string, id: string, changeReason: string) {
    return request<RecommenderConfig>(
      `/admin/recommender/configs/${id}/activate`,
      { method: 'POST', token, body: { change_reason: changeReason } }
    );
  },

  async rollbackRecommenderConfig(token: string, id: string, changeReason: string) {
    return request<RecommenderConfig>(
      `/admin/recommender/configs/${id}/rollback`,
      { method: 'POST', token, body: { change_reason: changeReason } }
    );
  },

  async getAuditLogs(token: string, limit = 100) {
    return request<AuditLog[]>(`/admin/recommender/audit?limit=${limit}`, { token });
  },

  // Weights Admin API (Full 49 bundle)
  async getAdminWeights(token: string) {
    return request<FlutterWeightsBundle>('/admin/weights/configs', { token });
  },

  async saveAdminWeights(token: string, bundle: FlutterWeightsBundle, changeReason: string) {
    const payload = {
      ...bundle,
      change_reason: changeReason,
    };
    return request<FlutterWeightsBundle>('/admin/weights/configs', {
      method: 'POST',
      token,
      body: payload,
    });
  },

  // Merchandising Rules & Simulator (v2)
  async listMerchandisingRules(token: string) {
    return request<{ rules: MerchRuleWithStats[] }>('/admin/merchandising/rules', { token });
  },

  async createMerchandisingRule(token: string, rule: Partial<MerchandisingRule>) {
    return request<MerchandisingRule>('/admin/merchandising/rules', {
      method: 'POST',
      token,
      body: rule,
    });
  },

  async updateMerchandisingRule(token: string, id: string, rule: Partial<MerchandisingRule>) {
    return request<MerchandisingRule>(`/admin/merchandising/rules/${id}`, {
      method: 'PUT',
      token,
      body: rule,
    });
  },

  async deleteMerchandisingRule(token: string, id: string) {
    return request<{ status: string; id: string }>(`/admin/merchandising/rules/${id}`, {
      method: 'DELETE',
      token,
    });
  },

  async previewMerchandising(
    token: string,
    payload: {
      client_id: string;
      k?: number;
      rule?: Partial<MerchandisingRule>;
      recommendation?: Partial<RecommenderConfig['recommendation']>;
    }
  ) {
    return request<MerchPreviewResponse>('/admin/merchandising/preview', {
      method: 'POST',
      token,
      body: payload,
    });
  },

  async getPilotMetrics(token: string) {
    return request<PilotMetricsResponse>('/admin/metrics/pilot', {
      method: 'GET',
      token,
    });
  },

  async getMockPosts(token: string) {
    return request<MockPostsResponse>('/admin/mock-posts', {
      method: 'GET',
      token,
    });
  },

  async seedMockPosts(token: string, count = 12) {
    return request<MockPostsResponse>('/admin/mock-posts/seed', {
      method: 'POST',
      token,
      body: { count },
    });
  },

  async toggleMockPosts(token: string, visible: boolean) {
    return request<MockPostsResponse>('/admin/mock-posts/toggle', {
      method: 'POST',
      token,
      body: { visible },
    });
  },

  async deleteMockPosts(token: string) {
    return request<{ status: string; deleted: number }>('/admin/mock-posts', {
      method: 'DELETE',
      token,
    });
  },

  async getIntegrationsDiagnostics(token: string) {
    return request<IntegrationsDiagnosticsResponse>('/admin/diagnostics/integrations', {
      method: 'GET',
      token,
    });
  },

  async probeBesearch(token: string) {
    return request<BesearchProbeResponse>('/admin/diagnostics/besearch-probe', {
      method: 'POST',
      token,
    });
  },
};
