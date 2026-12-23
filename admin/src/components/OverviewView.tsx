import React, { useState, useEffect, useCallback } from 'react';
import { useAuth } from '../context/useAuth';
import { api, API_BASE_URL } from '../services/api';
import type { RecommenderConfig, MerchRuleWithStats, PilotMetricsResponse } from '../types';
import type { ActiveTab } from './Layout';
import { 
  Activity, 
  CheckCircle2, 
  XCircle, 
  AlertTriangle, 
  Sliders, 
  Megaphone, 
  RefreshCw, 
  ArrowRight,
  ShieldCheck,
  FileEdit
} from 'lucide-react';

interface OverviewViewProps {
  onNavigate: (tab: ActiveTab) => void;
}

export const OverviewView: React.FC<OverviewViewProps> = ({ onNavigate }) => {
  const { idToken } = useAuth();
  const [loading, setLoading] = useState(true);
  const [recommenderConfig, setRecommenderConfig] = useState<RecommenderConfig | null>(null);
  const [merchRules, setMerchRules] = useState<MerchRuleWithStats[]>([]);
  const [pilotMetrics, setPilotMetrics] = useState<PilotMetricsResponse | null>(null);
  const [configsList, setConfigsList] = useState<RecommenderConfig[]>([]);
  const [healthInfo, setHealthInfo] = useState<{ ok: boolean; latencyMs: number } | null>(null);

  const loadData = useCallback(async () => {
    setLoading(true);
    try {
      const [health, recRes] = await Promise.all([
        api.checkHealth(),
        api.getPublicRecommenderConfig(),
      ]);
      setHealthInfo(health);
      if (recRes.data) setRecommenderConfig(recRes.data);

      const token = idToken || '';
      const [list, merchRes, metricsRes] = await Promise.all([
        idToken ? api.listRecommenderConfigs(idToken) : Promise.resolve({ data: undefined, status: 0 }),
        api.listMerchandisingRules(token),
        api.getPilotMetrics(token),
      ]);
      if (list.data) setConfigsList(list.data);
      if (merchRes.data?.rules) setMerchRules(merchRes.data.rules);
      if (metricsRes.data) setPilotMetrics(metricsRes.data);
    } catch (err) {
      console.error('Erro ao carregar visão geral:', err);
    } finally {
      setLoading(false);
    }
  }, [idToken]);

  useEffect(() => {
    loadData();
  }, [loadData]);

  const draftConfigs = configsList.filter((c) => c.status === 'draft');

  if (loading) {
    return (
      <div style={{ padding: '48px', textAlign: 'center', color: 'var(--text-muted)' }}>
        <RefreshCw size={22} className="spinning" style={{ margin: '0 auto 12px' }} />
        <p style={{ fontSize: '13px' }}>Carregando telemetria e visão geral operacional...</p>
      </div>
    );
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px', maxWidth: '1200px' }}>
      {/* Header bar */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '14px' }}>
        <div>
          <h2 style={{ fontSize: '20px', fontWeight: 700, letterSpacing: '-0.3px', margin: '0 0 4px 0', color: 'var(--text-main)' }}>
            Visão Geral do Sistema
          </h2>
          <p style={{ color: 'var(--text-muted)', fontSize: '13px', margin: 0 }}>
            Resumo em tempo real dos motores de recomendação e sincronização de produção.
          </p>
        </div>
        <button onClick={loadData} className="btn btn-secondary">
          <RefreshCw size={14} />
          Atualizar Dados
        </button>
      </div>

      {/* Draft Alert Banner (if pending drafts exist) */}
      {draftConfigs.length > 0 && (
        <div style={{
          background: 'rgba(245, 158, 11, 0.08)',
          border: '1px solid rgba(245, 158, 11, 0.3)',
          borderRadius: 'var(--radius-md)',
          padding: '12px 16px',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '12px',
          flexWrap: 'wrap'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
            <AlertTriangle size={18} color="#FBBF24" />
            <div>
              <div style={{ fontSize: '13px', fontWeight: 600, color: '#FBBF24' }}>
                {draftConfigs.length} {draftConfigs.length === 1 ? 'rascunho pendente' : 'rascunhos pendentes'} no Firestore
              </div>
              <div style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                Existem parâmetros salvos que ainda não foram publicados no Go BFF.
              </div>
            </div>
          </div>
          <button
            onClick={() => onNavigate('recommender')}
            className="btn btn-secondary"
            style={{ fontSize: '12px', padding: '6px 12px', borderColor: 'rgba(245, 158, 11, 0.4)', color: '#FBBF24' }}
          >
            <FileEdit size={13} />
            Ver Rascunhos Pendentes
          </button>
        </div>
      )}

      {/* Main KPI Cards Grid */}
      <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(320px, 1fr))', gap: '16px' }}>
        {/* Service Health Card */}
        <div className="glass-panel" style={{ padding: '20px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '14px' }}>
            <span style={{ fontSize: '11px', textTransform: 'uppercase', letterSpacing: '0.6px', fontWeight: 700, color: 'var(--text-dim)' }}>
              Infraestrutura BFF Go
            </span>
            <Activity size={16} color="var(--primary)" />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px', marginBottom: '8px' }}>
            {healthInfo?.ok ? (
              <>
                <CheckCircle2 size={20} color="var(--success-text)" />
                <span style={{ fontSize: '17px', fontWeight: 700, color: 'var(--success-text)' }}>
                  Operacional ({healthInfo.latencyMs}ms)
                </span>
              </>
            ) : (
              <>
                <XCircle size={20} color="var(--danger-text)" />
                <span style={{ fontSize: '17px', fontWeight: 700, color: 'var(--danger-text)' }}>
                  Inacessível
                </span>
              </>
            )}
          </div>
          <div style={{ fontSize: '12px', color: 'var(--text-muted)', marginBottom: '14px' }}>
            Gateway Cloud Run em São Paulo conectado ao Firestore e catálogo VTEX.
          </div>
          <div style={{ paddingTop: '12px', borderTop: '1px solid var(--border-subtle)', display: 'flex', justifyContent: 'space-between', fontSize: '11px', color: 'var(--text-dim)' }}>
            <span>URL: <code>{API_BASE_URL}</code></span>
            <span>RWMutex ativo</span>
          </div>
        </div>

        {/* Active Recommender Config Card */}
        <div className="glass-panel" style={{ padding: '20px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '14px' }}>
            <span style={{ fontSize: '11px', textTransform: 'uppercase', letterSpacing: '0.6px', fontWeight: 700, color: 'var(--text-dim)' }}>
              Recomendador Online (BFF)
            </span>
            <Sliders size={16} color="var(--primary)" />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '10px' }}>
            <span style={{ fontSize: '16px', fontWeight: 700, color: 'var(--text-main)', fontFamily: 'var(--font-mono)' }}>
              {recommenderConfig?.version || 'Config Padrão'}
            </span>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>Ativa</span>
          </div>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(3, 1fr)', gap: '8px', marginBottom: '14px', background: 'var(--bg-canvas)', padding: '10px', borderRadius: 'var(--radius-sm)' }}>
            <div>
              <span style={{ fontSize: '10px', color: 'var(--text-dim)', display: 'block' }}>Alpha</span>
              <span style={{ fontSize: '13px', fontWeight: 600, fontFamily: 'var(--font-mono)', color: 'var(--primary)' }}>
                {recommenderConfig?.recommendation.hybrid_alpha ?? 0.7}
              </span>
            </div>
            <div>
              <span style={{ fontSize: '10px', color: 'var(--text-dim)', display: 'block' }}>UCB C</span>
              <span style={{ fontSize: '13px', fontWeight: 600, fontFamily: 'var(--font-mono)', color: 'var(--primary)' }}>
                {recommenderConfig?.recommendation.ucb_c ?? 0.5}
              </span>
            </div>
            <div>
              <span style={{ fontSize: '10px', color: 'var(--text-dim)', display: 'block' }}>Post Gap</span>
              <span style={{ fontSize: '13px', fontWeight: 600, fontFamily: 'var(--font-mono)', color: 'var(--primary)' }}>
                {recommenderConfig?.feed.post_gap ?? 4}
              </span>
            </div>
          </div>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', paddingTop: '10px', borderTop: '1px solid var(--border-subtle)' }}>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)' }}>
              Atualizado por {recommenderConfig?.created_by || 'system'}
            </span>
            <button
              onClick={() => onNavigate('recommender')}
              style={{ background: 'none', border: 'none', color: 'var(--primary)', cursor: 'pointer', fontSize: '12px', fontWeight: 600, display: 'flex', alignItems: 'center', gap: '4px' }}
            >
              Configurar <ArrowRight size={13} />
            </button>
          </div>
        </div>

        {/* Merchandising Campaigns Card (v2) */}
        <div className="glass-panel" style={{ padding: '20px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '14px' }}>
            <span style={{ fontSize: '11px', textTransform: 'uppercase', letterSpacing: '0.6px', fontWeight: 700, color: 'var(--text-dim)' }}>
              Campanhas & Merchandising (v2)
            </span>
            <Megaphone size={16} color="var(--primary)" />
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '8px' }}>
            <span style={{ fontSize: '16px', fontWeight: 700, color: 'var(--text-main)', fontFamily: 'var(--font-mono)' }}>
              {merchRules.filter((r) => r.active).length} ativas
            </span>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>
              {merchRules.length} cadastradas
            </span>
          </div>
          <div style={{ fontSize: '12px', color: 'var(--text-muted)', marginBottom: '14px', lineHeight: '1.4' }}>
            Regras comerciais em tempo real no BFF Go para priorizar marcas, linhas, categorias ou SKUs.
          </div>
          <div style={{ background: 'var(--bg-canvas)', padding: '8px 10px', borderRadius: 'var(--radius-sm)', marginBottom: '12px', fontSize: '11px', color: 'var(--text-dim)' }}>
            Sync via Firestore Snapshot Listener • Efeito &lt; 1s sem redeploy
          </div>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', paddingTop: '10px', borderTop: '1px solid var(--border-subtle)' }}>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)' }}>
              Motor v2 (Backend Único)
            </span>
            <button
              onClick={() => onNavigate('merchandising')}
              style={{ background: 'none', border: 'none', color: 'var(--primary)', cursor: 'pointer', fontSize: '12px', fontWeight: 600, display: 'flex', alignItems: 'center', gap: '4px' }}
            >
              Gerenciar Campanhas <ArrowRight size={13} />
            </button>
          </div>
        </div>
      </div>

      {/* Pilot Quantitative Metrics */}
      {pilotMetrics && (
        <div className="glass-panel" style={{ padding: '20px', display: 'flex', flexDirection: 'column', gap: '16px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '8px' }}>
            <div>
              <h3 style={{ fontSize: '14px', fontWeight: 700, color: 'var(--text-main)', margin: 0 }}>
                Métricas Quantitativas do Piloto (Tempo Real)
              </h3>
              <p style={{ fontSize: '12px', color: 'var(--text-muted)', margin: '2px 0 0 0' }}>
                Baseado nos últimos {pilotMetrics.sampled_events} eventos • {pilotMetrics.unique_users} usuário(s) ativos • {pilotMetrics.unique_categories} categorias atingidas
              </p>
            </div>
            <span className="badge badge-info">
              {pilotMetrics.impressions} impressões
            </span>
          </div>

          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(170px, 1fr))', gap: '12px' }}>
            <div style={{ background: 'var(--bg-canvas)', padding: '12px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--border-subtle)' }}>
              <div style={{ fontSize: '11px', color: 'var(--text-muted)', marginBottom: '4px' }}>CTR de Clickout</div>
              <div style={{ fontSize: '20px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: 'var(--primary)' }}>
                {(pilotMetrics.clickout_ctr * 100).toFixed(1)}%
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '2px' }}>
                {pilotMetrics.clickouts} cliques p/ comprar
              </div>
            </div>

            <div style={{ background: 'var(--bg-canvas)', padding: '12px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--border-subtle)' }}>
              <div style={{ fontSize: '11px', color: 'var(--text-muted)', marginBottom: '4px' }}>Taxa de Engajamento</div>
              <div style={{ fontSize: '20px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: 'var(--success-text)' }}>
                {(pilotMetrics.engagement_rate * 100).toFixed(1)}%
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '2px' }}>
                {pilotMetrics.likes} likes • {pilotMetrics.bookmarks} salvos
              </div>
            </div>

            <div style={{ background: 'var(--bg-canvas)', padding: '12px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--border-subtle)' }}>
              <div style={{ fontSize: '11px', color: 'var(--text-muted)', marginBottom: '4px' }}>Taxa de Skip Rápido</div>
              <div style={{ fontSize: '20px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: '#F59E0B' }}>
                {(pilotMetrics.skip_rate * 100).toFixed(1)}%
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '2px' }}>
                {pilotMetrics.skips} pulos rápidos
              </div>
            </div>

            <div style={{ background: 'var(--bg-canvas)', padding: '12px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--border-subtle)' }}>
              <div style={{ fontSize: '11px', color: 'var(--text-muted)', marginBottom: '4px' }}>Tempo de Atenção</div>
              <div style={{ fontSize: '20px', fontWeight: 700, fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>
                {pilotMetrics.dwells}
              </div>
              <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '2px' }}>
                eventos de permanência
              </div>
            </div>
          </div>

          {pilotMetrics.top_products.length > 0 && (
            <div style={{ overflowX: 'auto' }}>
              <div style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-secondary)', marginBottom: '8px' }}>
                Top Produtos por Sinais Positivos
              </div>
              <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: '12px' }}>
                <thead>
                  <tr style={{ borderBottom: '1px solid var(--border-subtle)', color: 'var(--text-dim)', textAlign: 'left' }}>
                    <th style={{ padding: '6px 8px' }}>SKU</th>
                    <th style={{ padding: '6px 8px' }}>Produto</th>
                    <th style={{ padding: '6px 8px' }}>Categoria</th>
                    <th style={{ padding: '6px 8px', textAlign: 'right' }}>Impr.</th>
                    <th style={{ padding: '6px 8px', textAlign: 'right' }}>Likes</th>
                    <th style={{ padding: '6px 8px', textAlign: 'right' }}>Clickouts</th>
                    <th style={{ padding: '6px 8px', textAlign: 'right' }}>CTR</th>
                  </tr>
                </thead>
                <tbody>
                  {pilotMetrics.top_products.map((p) => (
                    <tr key={p.product_id} style={{ borderBottom: '1px solid var(--border-subtle)' }}>
                      <td style={{ padding: '6px 8px', fontFamily: 'var(--font-mono)', color: 'var(--text-dim)' }}>{p.product_id}</td>
                      <td style={{ padding: '6px 8px', color: 'var(--text-main)', fontWeight: 500 }}>{p.name}</td>
                      <td style={{ padding: '6px 8px', color: 'var(--text-muted)' }}>{p.category || '-'}</td>
                      <td style={{ padding: '6px 8px', textAlign: 'right', fontFamily: 'var(--font-mono)' }}>{p.impressions}</td>
                      <td style={{ padding: '6px 8px', textAlign: 'right', fontFamily: 'var(--font-mono)' }}>{p.likes}</td>
                      <td style={{ padding: '6px 8px', textAlign: 'right', fontFamily: 'var(--font-mono)', color: 'var(--primary)' }}>{p.clickouts}</td>
                      <td style={{ padding: '6px 8px', textAlign: 'right', fontFamily: 'var(--font-mono)' }}>{(p.ctr * 100).toFixed(1)}%</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {/* Quick Access & Operations Section */}
      <div className="glass-panel" style={{ padding: '20px' }}>
        <h3 style={{ fontSize: '14px', fontWeight: 600, color: 'var(--text-main)', marginBottom: '14px', display: 'flex', alignItems: 'center', gap: '8px' }}>
          <ShieldCheck size={16} color="var(--primary)" />
          Atalhos de Operação & Governança
        </h3>
        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(220px, 1fr))', gap: '12px' }}>
          <button
            type="button"
            onClick={() => onNavigate('recommender')}
            className="shortcut-card"
          >
            <div style={{ fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>
              1. Calibrar Recomendação Online
            </div>
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', lineHeight: 1.4 }}>
              Ajustar pesos da equação v2, exploração UCB e ritmo de posts
            </div>
          </button>

          <button
            type="button"
            onClick={() => onNavigate('merchandising')}
            className="shortcut-card"
          >
            <div style={{ fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>
              2. Campanhas & Simulador (v2)
            </div>
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', lineHeight: 1.4 }}>
              Promover marcas, linhas, categorias e simular feed por cliente
            </div>
          </button>

          <button
            type="button"
            onClick={() => onNavigate('audit')}
            className="shortcut-card"
          >
            <div style={{ fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>
              3. Histórico & Rollback
            </div>
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', lineHeight: 1.4 }}>
              Reverter configurações anteriores com segurança em 1 clique
            </div>
          </button>

          <button
            type="button"
            onClick={() => onNavigate('diagnostics')}
            className="shortcut-card"
          >
            <div style={{ fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>
              4. Sistema & Conectividade
            </div>
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', lineHeight: 1.4 }}>
              Testar endpoints do Go BFF e integridade de cache
            </div>
          </button>
        </div>
      </div>
    </div>
  );
};
