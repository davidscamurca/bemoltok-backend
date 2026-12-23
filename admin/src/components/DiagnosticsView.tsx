import React, { useState, useEffect, useCallback } from 'react';
import { useAuth } from '../context/useAuth';
import { api, API_BASE_URL } from '../services/api';
import type { MockPostsResponse, IntegrationsDiagnosticsResponse, BesearchProbeResponse } from '../types';
import { Activity, RefreshCw, CheckCircle2, XCircle, Clock, Server, Sparkles, Eye, EyeOff, Trash2, ShieldAlert, Play } from 'lucide-react';

export const DiagnosticsView: React.FC = () => {
  const { idToken } = useAuth();
  const [loading, setLoading] = useState(true);
  const [recommenderRes, setRecommenderRes] = useState<unknown>(null);
  const [merchRes, setMerchRes] = useState<unknown>(null);
  const [healthInfo, setHealthInfo] = useState<{ ok: boolean; latencyMs: number } | null>(null);
  const [mockPosts, setMockPosts] = useState<MockPostsResponse | null>(null);
  const [mockBusy, setMockBusy] = useState(false);
  const [mockFeedback, setMockFeedback] = useState<string | null>(null);
  const [confirmDeleteMocks, setConfirmDeleteMocks] = useState(false);
  const [integrations, setIntegrations] = useState<IntegrationsDiagnosticsResponse | null>(null);
  const [probeResult, setProbeResult] = useState<BesearchProbeResponse | null>(null);
  const [probingBesearch, setProbingBesearch] = useState(false);

  const loadMockPosts = useCallback(async () => {
    const res = await api.getMockPosts(idToken || '');
    if (res.data) setMockPosts(res.data);
  }, [idToken]);

  const loadIntegrations = useCallback(async () => {
    const res = await api.getIntegrationsDiagnostics(idToken || '');
    if (res.data) setIntegrations(res.data);
  }, [idToken]);

  const handleProbeBesearch = async () => {
    setProbingBesearch(true);
    const res = await api.probeBesearch(idToken || '');
    if (res.data) {
      setProbeResult(res.data);
      await loadIntegrations();
    }
    setProbingBesearch(false);
  };

  const handleSeedMocks = async () => {
    setMockBusy(true);
    setMockFeedback(null);
    setConfirmDeleteMocks(false);
    const res = await api.seedMockPosts(idToken || '', 12);
    if (res.data) {
      setMockPosts(res.data);
      setMockFeedback(`${res.data.total} posts mock criados/atualizados com produtos reais em estoque.`);
    } else {
      setMockFeedback(res.error || 'Erro ao gerar posts mock.');
    }
    setMockBusy(false);
  };

  const handleToggleMocks = async (visible: boolean) => {
    setMockBusy(true);
    setMockFeedback(null);
    setConfirmDeleteMocks(false);
    const res = await api.toggleMockPosts(idToken || '', visible);
    if (res.data) {
      setMockPosts(res.data);
      setMockFeedback(visible ? 'Posts mock reexibidos no app.' : 'Posts mock ocultados do app (sem apagar).');
    } else {
      setMockFeedback(res.error || 'Erro ao alternar visibilidade.');
    }
    setMockBusy(false);
  };

  const handleDeleteMocks = async () => {
    setMockBusy(true);
    setMockFeedback(null);
    const res = await api.deleteMockPosts(idToken || '');
    if (res.data) {
      setMockPosts({ total: 0, published: 0, hidden: 0, posts: [] });
      setMockFeedback(`${res.data.deleted} posts mock removidos permanentemente (likes e comentários incluídos).`);
    } else {
      setMockFeedback(res.error || 'Erro ao excluir posts mock.');
    }
    setConfirmDeleteMocks(false);
    setMockBusy(false);
  };

  const runDiagnostics = useCallback(async () => {
    setLoading(true);
    try {
      const health = await api.checkHealth();
      setHealthInfo(health);

      const rec = await api.getPublicRecommenderConfig();
      setRecommenderRes(rec);

      const merch = await api.listMerchandisingRules(idToken || '');
      setMerchRes(merch);

      await Promise.all([loadMockPosts(), loadIntegrations()]);
    } catch (err) {
      console.error('Falha ao rodar diagnóstico:', err);
    } finally {
      setLoading(false);
    }
  }, [idToken, loadMockPosts, loadIntegrations]);

  useEffect(() => {
    runDiagnostics();
  }, [runDiagnostics]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px', maxWidth: '1100px' }}>
      {/* Top action */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '16px' }}>
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <h3 style={{ fontSize: '18px', fontWeight: 700, letterSpacing: '-0.3px', margin: 0 }}>
              Sistema & Diagnóstico do BFF Go
            </h3>
            <span className={`badge ${healthInfo?.ok ? 'badge-active' : 'badge-draft'}`} style={{ fontSize: '10px' }}>
              {healthInfo?.ok ? 'BFF Online' : 'Aguardando Resposta'}
            </span>
          </div>
          <p style={{ color: 'var(--text-muted)', fontSize: '13px', marginTop: '4px' }}>
            Verifica a integridade dos endpoints públicos e valida a convergência de cache em memória (RWMutex).
          </p>
        </div>
        <button
          onClick={runDiagnostics}
          disabled={loading}
          className="btn btn-secondary"
        >
          <RefreshCw size={14} className={loading ? 'spinning' : ''} />
          {loading ? 'Testando...' : 'Reexecutar Diagnóstico'}
        </button>
      </div>

      {/* Telemetry Metric Cards */}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(280px, 1fr))', gap: '14px' }}>
        {/* Status Card */}
        <div className="glass-panel" style={{ padding: '16px 20px' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px', fontWeight: 600 }}>
              Status da Conexão
            </span>
            <Server size={16} color="var(--primary)" />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            {healthInfo?.ok ? (
              <>
                <CheckCircle2 size={18} color="var(--success-text)" />
                <span style={{ fontSize: '16px', fontWeight: 600, color: 'var(--success-text)' }}>Disponível</span>
              </>
            ) : (
              <>
                <XCircle size={18} color="var(--danger-text)" />
                <span style={{ fontSize: '16px', fontWeight: 600, color: 'var(--danger-text)' }}>Indisponível</span>
              </>
            )}
          </div>
          <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '8px', fontFamily: 'var(--font-mono)' }}>
            URL: {API_BASE_URL}
          </div>
        </div>

        {/* Latency Card */}
        <div className="glass-panel" style={{ padding: '16px 20px' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px', fontWeight: 600 }}>
              Latência de Resposta (GET)
            </span>
            <Clock size={16} color="#F59E0B" />
          </div>
          <div style={{ display: 'flex', alignItems: 'baseline', gap: '6px' }}>
            <span style={{ fontSize: '24px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>
              {healthInfo?.latencyMs ?? 0}
            </span>
            <span style={{ fontSize: '13px', color: 'var(--text-muted)' }}>ms</span>
          </div>
          <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '6px' }}>
            Health-check em tempo real
          </div>
        </div>

        {/* Memory Cache Card */}
        <div className="glass-panel" style={{ padding: '16px 20px' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px', fontWeight: 600 }}>
              Cache em Memória
            </span>
            <Activity size={16} color="#818CF8" />
          </div>
          <div style={{ fontSize: '16px', fontWeight: 600, color: 'var(--text-main)' }}>
            RWMutex Sincronizado
          </div>
          <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '8px' }}>
            Polling de convergência: ~30 segundos
          </div>
        </div>
      </div>

      {/* BeSearch / Entra ID Live Diagnostics & Error Logs */}
      <div className="glass-panel" style={{ padding: '20px', display: 'flex', flexDirection: 'column', gap: '14px' }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '12px' }}>
          <div>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
              <ShieldAlert size={16} color="var(--primary)" />
              <h4 style={{ margin: 0, fontSize: '15px', fontWeight: 700, color: 'var(--text-main)' }}>
                Integrações & Logs de Erro (BeSearch / Entra ID / VTEX)
              </h4>
              <span className={`badge ${integrations?.besearch.configured ? 'badge-active' : 'badge-draft'}`} style={{ fontSize: '10px' }}>
                {integrations?.besearch.configured ? 'BeSearch Configurado' : 'BeSearch Desativado'}
              </span>
              {integrations?.besearch.circuit_open && (
                <span className="badge badge-draft" style={{ fontSize: '10px', color: 'var(--danger-text)', borderColor: 'rgba(239, 68, 68, 0.4)' }}>
                  Circuit Breaker Aberto
                </span>
              )}
              {integrations?.besearch.has_cached_token && (
                <span className="badge badge-active" style={{ fontSize: '10px' }}>
                  Token OAuth2 Ativo
                </span>
              )}
            </div>
            <p style={{ margin: '4px 0 0', fontSize: '12px', color: 'var(--text-muted)' }}>
              Testa ao vivo a emissão de token no Microsoft Entra ID e a chamada <code>/saude</code> no APIM, exibindo os últimos 50 eventos/erros sanitizados (sem segredos ou tokens).
            </p>
          </div>

          <button
            onClick={handleProbeBesearch}
            disabled={probingBesearch}
            className="btn btn-primary"
            style={{ fontSize: '12px' }}
          >
            <Play size={13} />
            {probingBesearch ? 'Testando Entra ID...' : 'Testar BeSearch Agora'}
          </button>
        </div>

        {/* Summary Metadata Strip */}
        {integrations && (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: '10px' }}>
            <div style={{ padding: '10px 12px', borderRadius: 'var(--radius-sm)', background: 'var(--bg-canvas)', border: '1px solid var(--border-subtle)', fontSize: '12px' }}>
              <div style={{ color: 'var(--text-dim)', fontSize: '10px', textTransform: 'uppercase', fontWeight: 600 }}>BeSearch APIM</div>
              <div style={{ fontFamily: 'var(--font-mono)', fontSize: '11px', color: 'var(--text-main)', marginTop: 2, wordBreak: 'break-all' }}>
                {integrations.besearch.base_url || '—'}
              </div>
              {integrations.besearch.client_id && (
                <div style={{ fontFamily: 'var(--font-mono)', fontSize: '10px', color: 'var(--text-dim)', marginTop: 2 }}>
                  Client ID: {integrations.besearch.client_id}
                </div>
              )}
            </div>
            <div style={{ padding: '10px 12px', borderRadius: 'var(--radius-sm)', background: 'var(--bg-canvas)', border: '1px solid var(--border-subtle)', fontSize: '12px' }}>
              <div style={{ color: 'var(--text-dim)', fontSize: '10px', textTransform: 'uppercase', fontWeight: 600 }}>Catálogo VTEX</div>
              <div style={{ fontFamily: 'var(--font-mono)', fontSize: '11px', color: 'var(--text-main)', marginTop: 2 }}>
                {integrations.vtex.configured ? integrations.vtex.host : 'Não configurado'}
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: 2 }}>
                Filtro de estoque: {integrations.vtex.filter_stock ? 'Ligado' : 'Desligado'}
              </div>
            </div>
            <div style={{ padding: '10px 12px', borderRadius: 'var(--radius-sm)', background: 'var(--bg-canvas)', border: '1px solid var(--border-subtle)', fontSize: '12px' }}>
              <div style={{ color: 'var(--text-dim)', fontSize: '10px', textTransform: 'uppercase', fontWeight: 600 }}>Runtime BFF</div>
              <div style={{ fontSize: '12px', color: 'var(--text-main)', marginTop: 2, fontWeight: 600 }}>
                Motor {integrations.runtime.engine_version} · {integrations.runtime.total_products.toLocaleString('pt-BR')} SKUs
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: 2 }}>
                {integrations.runtime.cached_profiles} perfis em RAM · {integrations.runtime.active_merch_rules} campanhas ativas
              </div>
            </div>
          </div>
        )}

        {/* Active Probe Result */}
        {probeResult && (
          <div style={{
            padding: '12px 14px',
            borderRadius: 'var(--radius-sm)',
            border: `1px solid ${probeResult.entra_id_ok && probeResult.apim_ok ? 'rgba(16, 185, 129, 0.4)' : 'rgba(239, 68, 68, 0.4)'}`,
            background: probeResult.entra_id_ok && probeResult.apim_ok ? 'rgba(16, 185, 129, 0.06)' : 'rgba(239, 68, 68, 0.06)',
            display: 'flex',
            flexDirection: 'column',
            gap: '6px',
            fontSize: '12px',
          }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap', fontWeight: 600 }}>
              {probeResult.entra_id_ok ? (
                <span style={{ color: 'var(--success-text)' }}>Passo 1 (Entra ID): OK ({probeResult.entra_id_latency_ms}ms)</span>
              ) : (
                <span style={{ color: 'var(--danger-text)' }}>
                  Passo 1 (Entra ID): BLOQUEADO {probeResult.entra_id_code ? `[${probeResult.entra_id_code}]` : ''} ({probeResult.entra_id_latency_ms}ms)
                </span>
              )}
              <span style={{ color: 'var(--text-dim)' }}>·</span>
              {probeResult.entra_id_ok ? (
                probeResult.apim_ok ? (
                  <span style={{ color: 'var(--success-text)' }}>Passo 2 (APIM /saude): HTTP {probeResult.apim_status} OK ({probeResult.apim_latency_ms}ms)</span>
                ) : (
                  <span style={{ color: 'var(--danger-text)' }}>Passo 2 (APIM /saude): FALHOU HTTP {probeResult.apim_status || '—'}</span>
                )
              ) : (
                <span style={{ color: 'var(--text-dim)' }}>Passo 2 (APIM /saude): não executado</span>
              )}
            </div>
            {(probeResult.entra_id_error || probeResult.apim_error) && (
              <div style={{ fontFamily: 'var(--font-mono)', fontSize: '11px', color: 'var(--danger-text)', wordBreak: 'break-word' }}>
                {probeResult.entra_id_error || probeResult.apim_error}
              </div>
            )}
          </div>
        )}

        {/* Recent Integration Logs */}
        <div>
          <div style={{ fontSize: '11px', fontWeight: 600, textTransform: 'uppercase', letterSpacing: '0.4px', color: 'var(--text-dim)', marginBottom: '8px' }}>
            Logs Recentes do BeSearch / Entra ID ({integrations?.besearch.recent_logs?.length ?? 0})
          </div>
          {(integrations?.besearch.recent_logs?.length ?? 0) === 0 ? (
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', padding: '12px', borderRadius: 'var(--radius-sm)', background: 'var(--bg-canvas)', border: '1px solid var(--border-subtle)' }}>
              Nenhum erro ou teste registrado nesta instância desde a última subida. Clique em <strong>Testar BeSearch Agora</strong> para validar ao vivo.
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '6px', maxHeight: '260px', overflowY: 'auto' }}>
              {integrations!.besearch.recent_logs.map((entry, idx) => (
                <div
                  key={`${entry.timestamp}-${idx}`}
                  style={{
                    padding: '8px 10px',
                    borderRadius: 'var(--radius-sm)',
                    background: 'var(--bg-canvas)',
                    border: `1px solid ${entry.ok ? 'rgba(16, 185, 129, 0.3)' : 'rgba(239, 68, 68, 0.25)'}`,
                    fontSize: '11px',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: '4px',
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                    <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-dim)' }}>
                      {new Date(entry.timestamp).toLocaleString('pt-BR')}
                    </span>
                    <span style={{
                      fontFamily: 'var(--font-mono)',
                      fontWeight: 700,
                      padding: '1px 6px',
                      borderRadius: '4px',
                      background: entry.ok ? 'rgba(16, 185, 129, 0.12)' : 'rgba(239, 68, 68, 0.12)',
                      color: entry.ok ? 'var(--success-text)' : 'var(--danger-text)',
                    }}>
                      {entry.ok ? 'OK' : (entry.error_code || 'ERRO')}
                    </span>
                    <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-main)', fontWeight: 600 }}>
                      {entry.stage} {entry.method ? `· ${entry.method}` : ''} {entry.path || ''}
                    </span>
                    {entry.status_code ? (
                      <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-dim)' }}>HTTP {entry.status_code}</span>
                    ) : null}
                    {entry.latency_ms ? (
                      <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-dim)' }}>{entry.latency_ms}ms</span>
                    ) : null}
                  </div>
                  <div style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-muted)', wordBreak: 'break-word' }}>
                    {entry.message}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Mock Posts Management */}
      <div className="glass-panel" style={{ padding: '20px', display: 'flex', flexDirection: 'column', gap: '14px' }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '12px' }}>
          <div>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
              <Sparkles size={16} color="var(--primary)" />
              <h4 style={{ margin: 0, fontSize: '15px', fontWeight: 700, color: 'var(--text-main)' }}>
                Posts Mock (Reviews de Teste)
              </h4>
              <span className="badge badge-active" style={{ fontSize: '10px' }}>
                {mockPosts?.published ?? 0} publicados
              </span>
              {(mockPosts?.hidden ?? 0) > 0 && (
                <span className="badge badge-draft" style={{ fontSize: '10px' }}>
                  {mockPosts?.hidden} ocultos
                </span>
              )}
            </div>
            <p style={{ margin: '4px 0 0', fontSize: '12px', color: 'var(--text-muted)' }}>
              Gera até 12 reviews de demonstração usando produtos reais em estoque da VTEX (marcados com <code>is_mock: true</code>).
              Você pode ocultar ou remover tudo com 1 clique sem afetar posts reais de colaboradores.
            </p>
          </div>

          <div style={{ display: 'flex', gap: '8px', flexWrap: 'wrap' }}>
            <button onClick={handleSeedMocks} disabled={mockBusy} className="btn btn-primary" style={{ fontSize: '12px' }}>
              <Sparkles size={13} />
              {mockBusy ? 'Processando...' : (mockPosts?.total ?? 0) > 0 ? 'Recriar Mocks' : 'Gerar 12 Mocks'}
            </button>
            {(mockPosts?.total ?? 0) > 0 && (mockPosts?.published ?? 0) > 0 && (
              <button onClick={() => handleToggleMocks(false)} disabled={mockBusy} className="btn btn-secondary" style={{ fontSize: '12px' }}>
                <EyeOff size={13} />
                Ocultar no App
              </button>
            )}
            {(mockPosts?.total ?? 0) > 0 && (mockPosts?.published ?? 0) === 0 && (
              <button onClick={() => handleToggleMocks(true)} disabled={mockBusy} className="btn btn-secondary" style={{ fontSize: '12px' }}>
                <Eye size={13} />
                Reexibir no App
              </button>
            )}
            {(mockPosts?.total ?? 0) > 0 && !confirmDeleteMocks && (
              <button
                onClick={() => setConfirmDeleteMocks(true)}
                disabled={mockBusy}
                className="btn btn-secondary"
                style={{ fontSize: '12px', color: 'var(--danger-text)', borderColor: 'rgba(239, 68, 68, 0.35)' }}
              >
                <Trash2 size={13} />
                Remover Tudo
              </button>
            )}
            {confirmDeleteMocks && (
              <div style={{ display: 'flex', gap: '6px', alignItems: 'center' }}>
                <button
                  onClick={handleDeleteMocks}
                  disabled={mockBusy}
                  className="btn btn-secondary"
                  style={{ fontSize: '12px', background: 'rgba(239, 68, 68, 0.12)', color: 'var(--danger-text)', borderColor: 'rgba(239, 68, 68, 0.5)' }}
                >
                  Confirmar Exclusão
                </button>
                <button
                  onClick={() => setConfirmDeleteMocks(false)}
                  disabled={mockBusy}
                  className="btn btn-secondary"
                  style={{ fontSize: '12px' }}
                >
                  Cancelar
                </button>
              </div>
            )}
          </div>
        </div>

        {mockFeedback && (
          <div style={{ fontSize: '12px', padding: '8px 12px', borderRadius: 'var(--radius-sm)', background: 'var(--bg-canvas)', border: '1px solid var(--border-subtle)', color: 'var(--text-main)' }}>
            {mockFeedback}
          </div>
        )}

        {(mockPosts?.posts?.length ?? 0) > 0 && (
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(260px, 1fr))', gap: '10px', maxHeight: '260px', overflowY: 'auto' }}>
            {mockPosts!.posts.map((mp) => (
              <div
                key={mp.id}
                style={{
                  display: 'flex',
                  gap: '10px',
                  padding: '10px',
                  borderRadius: 'var(--radius-sm)',
                  border: '1px solid var(--border-subtle)',
                  background: 'var(--bg-canvas)',
                  opacity: mp.status === 'published' ? 1 : 0.6,
                }}
              >
                {mp.image_url && (
                  <img
                    src={mp.image_url}
                    alt={mp.product_id}
                    style={{ width: 44, height: 44, objectFit: 'contain', borderRadius: 6, background: '#fff', flexShrink: 0 }}
                  />
                )}
                <div style={{ minWidth: 0, flex: 1 }}>
                  <div style={{ display: 'flex', justifyContent: 'space-between', gap: '6px', alignItems: 'center' }}>
                    <span style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                      {mp.author_label}
                    </span>
                    <span style={{ fontSize: '10px', color: mp.status === 'published' ? 'var(--success-text)' : 'var(--text-dim)', fontWeight: 600 }}>
                      {mp.status === 'published' ? 'Visível' : 'Oculto'}
                    </span>
                  </div>
                  <div style={{ fontSize: '11px', color: 'var(--text-dim)', fontFamily: 'var(--font-mono)' }}>
                    SKU {mp.product_id} · {mp.like_count} likes
                  </div>
                  <div style={{ fontSize: '11px', color: 'var(--text-muted)', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                    {mp.caption}
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {/* Raw Payload Previews */}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(460px, 1fr))', gap: '16px' }}>
        <div className="glass-panel" style={{ padding: '16px' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <span style={{ fontSize: '11px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: '#38BDF8', background: 'rgba(56, 189, 248, 0.1)', padding: '2px 6px', borderRadius: 'var(--radius-sm)' }}>
                GET
              </span>
              <span style={{ fontSize: '13px', fontFamily: 'var(--font-mono)', fontWeight: 600, color: 'var(--text-main)' }}>
                /config/recommender
              </span>
            </div>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>Público</span>
          </div>
          <pre style={{
            background: 'var(--bg-canvas)',
            padding: '12px',
            borderRadius: 'var(--radius-sm)',
            border: '1px solid var(--border-subtle)',
            fontSize: '11px',
            fontFamily: 'var(--font-mono)',
            color: 'var(--primary)',
            overflowX: 'auto',
            maxHeight: '280px',
            margin: 0
          }}>
            {JSON.stringify(recommenderRes, null, 2)}
          </pre>
        </div>

        <div className="glass-panel" style={{ padding: '16px' }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '10px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <span style={{ fontSize: '11px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: '#34D399', background: 'rgba(16, 185, 129, 0.1)', padding: '2px 6px', borderRadius: 'var(--radius-sm)' }}>
                GET
              </span>
              <span style={{ fontSize: '13px', fontFamily: 'var(--font-mono)', fontWeight: 600, color: 'var(--text-main)' }}>
                /admin/merchandising/rules
              </span>
            </div>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>Merchandising v2</span>
          </div>
          <pre style={{
            background: 'var(--bg-canvas)',
            padding: '12px',
            borderRadius: 'var(--radius-sm)',
            border: '1px solid var(--border-subtle)',
            fontSize: '11px',
            fontFamily: 'var(--font-mono)',
            color: 'var(--success-text)',
            overflowX: 'auto',
            maxHeight: '280px',
            margin: 0
          }}>
            {JSON.stringify(merchRes, null, 2)}
          </pre>
        </div>
      </div>
    </div>
  );
};
