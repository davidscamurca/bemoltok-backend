import React, { useState, useEffect, useCallback, useMemo } from 'react';
import { useAuth } from '../context/useAuth';
import { api } from '../services/api';
import type { RecommenderConfig, DiffEntry, MerchPreviewResponse } from '../types';
import { DiffModal } from './DiffModal';
import { PromptModal } from './PromptModal';
import { 
  Sliders, 
  RefreshCw, 
  Rocket, 
  CheckCircle2, 
  AlertCircle, 
  Save, 
  Clock, 
  User, 
  Layers,
  Sparkles,
  Code2,
  AlertTriangle,
  FileEdit,
  Play,
  ArrowUpRight,
  ArrowDownRight,
  Minus,
  Info
} from 'lucide-react';

const InfoHelp: React.FC<{ id: string; openId: string | null; onToggle: (id: string) => void; text: string }> = ({
  id,
  openId,
  onToggle,
  text,
}) => {
  const isOpen = openId === id;
  return (
    <button
      type="button"
      className="info-icon-btn"
      aria-label="Mais informações"
      aria-expanded={isOpen}
      title={text}
      onClick={() => onToggle(isOpen ? '' : id)}
    >
      <Info size={11} />
    </button>
  );
};

export const RecommenderView: React.FC = () => {
  const { idToken } = useAuth();
  const [activeConfig, setActiveConfig] = useState<RecommenderConfig | null>(null);
  const [configsList, setConfigsList] = useState<RecommenderConfig[]>([]);
  const [loading, setLoading] = useState(true);
  const [statusMessage, setStatusMessage] = useState<{ text: string; type: 'success' | 'error' } | null>(null);

  // Mode: simple vs advanced
  const [viewMode, setViewMode] = useState<'simple' | 'advanced'>('simple');
  const [openInfoId, setOpenInfoId] = useState<string | null>(null);
  const toggleInfo = (id: string) => setOpenInfoId((cur) => (cur === id || !id ? null : id));

  // Form parameters
  const [hybridAlpha, setHybridAlpha] = useState(0.70);
  const [ucbC, setUcbC] = useState(0.50);
  const [ucbGamma, setUcbGamma] = useState(0.20);
  const [ucbWarmThreshold, setUcbWarmThreshold] = useState(50);
  const [statsRefreshSeconds, setStatsRefreshSeconds] = useState(300);
  const [postGap, setPostGap] = useState(4);
  const [engineVersion, setEngineVersion] = useState<'v1' | 'v2'>('v2');
  const [wEmb, setWEmb] = useState(0.45);
  const [wAff, setWAff] = useState(0.30);
  const [wPop, setWPop] = useState(0.25);
  const [fatigueMax, setFatigueMax] = useState(0.50);
  const [fatigueK, setFatigueK] = useState(0.40);
  const [exploreRatio, setExploreRatio] = useState(0.20);
  const [maxConsecutiveCategory, setMaxConsecutiveCategory] = useState(2);
  const [versionName, setVersionName] = useState('');
  const [editingDraftId, setEditingDraftId] = useState<string | null>(null);

  // Modals
  const [diffModalOpen, setDiffModalOpen] = useState(false);
  const [pendingDiffs, setPendingDiffs] = useState<DiffEntry[]>([]);
  const [saveDraftModalOpen, setSaveDraftModalOpen] = useState(false);
  const [activateOldModalOpen, setActivateOldModalOpen] = useState(false);
  const [targetActivateConfigId, setTargetActivateConfigId] = useState<string | null>(null);

  // Parameter calibration simulator (Current active config vs Draft sliders)
  const [simClientId, setSimClientId] = useState('');
  const [simK, setSimK] = useState(10);
  const [simLoading, setSimLoading] = useState(false);
  const [simError, setSimError] = useState<string | null>(null);
  const [simResult, setSimResult] = useState<MerchPreviewResponse | null>(null);

  const handleSimulateParams = async () => {
    setSimLoading(true);
    setSimError(null);
    const res = await api.previewMerchandising(idToken || '', {
      client_id: simClientId.trim(),
      k: simK,
      recommendation: {
        engine_version: engineVersion,
        hybrid_alpha: hybridAlpha,
        ucb_c: ucbC,
        ucb_gamma: ucbGamma,
        ucb_warm_threshold: ucbWarmThreshold,
        stats_refresh_seconds: statsRefreshSeconds,
        w_emb: wEmb,
        w_aff: wAff,
        w_pop: wPop,
        fatigue_max: fatigueMax,
        fatigue_k: fatigueK,
        explore_ratio: exploreRatio,
        max_consecutive_category: maxConsecutiveCategory,
      },
    });
    if (res.error) {
      setSimError(res.error);
      setSimResult(null);
    } else if (res.data) {
      setSimResult(res.data);
    }
    setSimLoading(false);
  };

  const loadData = useCallback(async () => {
    setStatusMessage(null);
    try {
      const publicRes = await api.getPublicRecommenderConfig();
      if (publicRes.data) {
        const c = publicRes.data;
        setActiveConfig(c);
        if (!editingDraftId) {
          setHybridAlpha(c.recommendation.hybrid_alpha);
          setUcbC(c.recommendation.ucb_c);
          setUcbGamma(c.recommendation.ucb_gamma);
          setUcbWarmThreshold(c.recommendation.ucb_warm_threshold);
          setStatsRefreshSeconds(c.recommendation.stats_refresh_seconds);
          setPostGap(c.feed.post_gap);
          setEngineVersion(c.recommendation.engine_version === 'v1' ? 'v1' : 'v2');
          setWEmb(c.recommendation.w_emb ?? 0.45);
          setWAff(c.recommendation.w_aff ?? 0.30);
          setWPop(c.recommendation.w_pop ?? 0.25);
          setFatigueMax(c.recommendation.fatigue_max ?? 0.50);
          setFatigueK(c.recommendation.fatigue_k ?? 0.40);
          setExploreRatio(c.recommendation.explore_ratio ?? 0.20);
          setMaxConsecutiveCategory(c.recommendation.max_consecutive_category ?? 2);
        }
      }

      if (idToken) {
        const listRes = await api.listRecommenderConfigs(idToken);
        if (listRes.data) {
          setConfigsList(listRes.data);
        }
      }
    } catch (err) {
      console.error('Erro ao carregar configurações do recomendador:', err);
    } finally {
      setLoading(false);
    }
  }, [idToken, editingDraftId]);

  useEffect(() => {
    loadData();
  }, [loadData]);

  // Compute diffs against active server configuration
  const calculateDiffs = (): DiffEntry[] => {
    if (!activeConfig) return [];
    const diffs: DiffEntry[] = [];
    const r = activeConfig.recommendation;
    const f = activeConfig.feed;

    if (Math.abs(hybridAlpha - r.hybrid_alpha) > 0.001) {
      diffs.push({
        key: 'recommendation.hybrid_alpha',
        label: 'Alpha (Personalização vs Popularidade)',
        before: r.hybrid_alpha,
        after: hybridAlpha,
      });
    }
    if (Math.abs(ucbC - r.ucb_c) > 0.001) {
      diffs.push({
        key: 'recommendation.ucb_c',
        label: 'UCB C (Grau de Incerteza/Novidade)',
        before: r.ucb_c,
        after: ucbC,
      });
    }
    if (Math.abs(ucbGamma - r.ucb_gamma) > 0.001) {
      diffs.push({
        key: 'recommendation.ucb_gamma',
        label: 'UCB Gamma (Decaimento Temporal)',
        before: r.ucb_gamma,
        after: ucbGamma,
      });
    }
    if (ucbWarmThreshold !== r.ucb_warm_threshold) {
      diffs.push({
        key: 'recommendation.ucb_warm_threshold',
        label: 'Warm Threshold (Maturação)',
        before: r.ucb_warm_threshold,
        after: ucbWarmThreshold,
        unit: 'impressões',
      });
    }
    if (statsRefreshSeconds !== r.stats_refresh_seconds) {
      diffs.push({
        key: 'recommendation.stats_refresh_seconds',
        label: 'Intervalo de Stats Refresh',
        before: r.stats_refresh_seconds,
        after: statsRefreshSeconds,
        unit: 'segundos',
      });
    }
    if (postGap !== f.post_gap) {
      diffs.push({
        key: 'feed.post_gap',
        label: 'Post Gap (Distância entre Produtos)',
        before: f.post_gap,
        after: postGap,
        unit: 'vídeos',
      });
    }
    if (engineVersion !== (r.engine_version ?? 'v2')) {
      diffs.push({
        key: 'recommendation.engine_version',
        label: 'Motor de Ranking (v1/v2)',
        before: r.engine_version ?? 'v2',
        after: engineVersion,
      });
    }
    if (Math.abs(wEmb - (r.w_emb ?? 0.45)) > 0.001) {
      diffs.push({ key: 'recommendation.w_emb', label: 'Peso Embeddings (w_emb)', before: r.w_emb ?? 0.45, after: wEmb });
    }
    if (Math.abs(wAff - (r.w_aff ?? 0.30)) > 0.001) {
      diffs.push({ key: 'recommendation.w_aff', label: 'Peso Atributos (w_aff)', before: r.w_aff ?? 0.30, after: wAff });
    }
    if (Math.abs(wPop - (r.w_pop ?? 0.25)) > 0.001) {
      diffs.push({ key: 'recommendation.w_pop', label: 'Peso Popularidade (w_pop)', before: r.w_pop ?? 0.25, after: wPop });
    }
    if (Math.abs(fatigueMax - (r.fatigue_max ?? 0.50)) > 0.001) {
      diffs.push({ key: 'recommendation.fatigue_max', label: 'Teto de Fadiga (fatigue_max)', before: r.fatigue_max ?? 0.50, after: fatigueMax });
    }
    if (Math.abs(fatigueK - (r.fatigue_k ?? 0.40)) > 0.001) {
      diffs.push({ key: 'recommendation.fatigue_k', label: 'Velocidade Fadiga (fatigue_k)', before: r.fatigue_k ?? 0.40, after: fatigueK });
    }
    if (Math.abs(exploreRatio - (r.explore_ratio ?? 0.20)) > 0.001) {
      diffs.push({ key: 'recommendation.explore_ratio', label: 'Exploração da Janela (explore_ratio)', before: r.explore_ratio ?? 0.20, after: exploreRatio });
    }
    if (maxConsecutiveCategory !== (r.max_consecutive_category ?? 2)) {
      diffs.push({ key: 'recommendation.max_consecutive_category', label: 'Anti-Monotonia (máx. seguidos)', before: r.max_consecutive_category ?? 2, after: maxConsecutiveCategory });
    }

    return diffs;
  };

  const diffs = calculateDiffs();
  const hasChanges = diffs.length > 0;

  // Risk assessments (A4)
  const riskWarnings = useMemo(() => {
    const list: { level: 'high' | 'medium' | 'low'; message: string; param: string }[] = [];

    if (postGap <= 2) {
      list.push({
        level: 'high',
        param: 'Frequência de Produtos (post_gap)',
        message: `post_gap = ${postGap}: fará o feed inserir conteúdo de produto com frequência muito alta, podendo prejudicar a retenção de vídeo.`
      });
    } else if (postGap >= 15) {
      list.push({
        level: 'medium',
        param: 'Frequência de Produtos (post_gap)',
        message: `post_gap = ${postGap}: distância muito longa entre produtos, reduzindo a exposição comercial do catálogo.`
      });
    }

    if (hybridAlpha <= 0.15) {
      list.push({
        level: 'high',
        param: 'Personalização (hybrid_alpha)',
        message: `hybrid_alpha = ${hybridAlpha}: desativa quase totalmente a IA de gosto pessoal do cliente, entregando apenas produtos mais vendidos.`
      });
    } else if (hybridAlpha >= 0.95) {
      list.push({
        level: 'high',
        param: 'Personalização (hybrid_alpha)',
        message: `hybrid_alpha = ${hybridAlpha}: ignora a popularidade global, podendo recomendar produtos de cauda longa com poucas vendas ou baixo apelo.`
      });
    }

    if (ucbC >= 2.2) {
      list.push({
        level: 'medium',
        param: 'Exploração UCB (ucb_c)',
        message: `ucb_c = ${ucbC}: otimismo excessivo favorecerá criadores e vídeos muito recentes sem validação de retenção.`
      });
    }

    if (statsRefreshSeconds <= 30) {
      list.push({
        level: 'high',
        param: 'Taxa de Recálculo (stats_refresh_seconds)',
        message: `stats_refresh_seconds = ${statsRefreshSeconds}s: intervalo agressivo aumentará os custos e operações de leitura/escrita no Firestore.`
      });
    }

    return list;
  }, [postGap, hybridAlpha, ucbC, statsRefreshSeconds]);

  const handleOpenDiffModal = () => {
    if (diffs.length === 0) {
      alert('Nenhuma alteração nos parâmetros foi detectada em relação à configuração ativa.');
      return;
    }
    setPendingDiffs(diffs);
    setDiffModalOpen(true);
  };

  const handleConfirmActivation = async (changeReason: string) => {
    if (!idToken) return;
    setStatusMessage(null);

    const version = versionName.trim() || `rec_v${Date.now()}`;
    const newConfig: Partial<RecommenderConfig> = {
      version,
      status: 'draft',
      recommendation: {
        hybrid_alpha: hybridAlpha,
        ucb_c: ucbC,
        ucb_gamma: ucbGamma,
        ucb_warm_threshold: ucbWarmThreshold,
        stats_refresh_seconds: statsRefreshSeconds,
        engine_version: engineVersion,
        w_emb: wEmb,
        w_aff: wAff,
        w_pop: wPop,
        fatigue_max: fatigueMax,
        fatigue_k: fatigueK,
        explore_ratio: exploreRatio,
        max_consecutive_category: maxConsecutiveCategory,
      },
      feed: {
        post_gap: postGap,
      },
      change_reason: changeReason,
    };

    // 1. Create draft in Firestore
    const draftRes = await api.createRecommenderConfigDraft(idToken, newConfig);
    if (draftRes.error || !draftRes.data) {
      throw new Error(draftRes.error || 'Falha ao salvar rascunho');
    }

    const createdId = draftRes.data.id;

    // 2. Activate draft
    const activateRes = await api.activateRecommenderConfig(idToken, createdId, changeReason);
    if (activateRes.error) {
      throw new Error(activateRes.error);
    }

    setEditingDraftId(null);
    setStatusMessage({
      text: `Configuração ${createdId} ativada com sucesso no backend Go!`,
      type: 'success',
    });

    await loadData();
  };

  const handleConfirmSaveDraft = async (reason: string) => {
    if (!idToken) return;
    const version = versionName.trim() || `draft_${Date.now()}`;
    const newConfig: Partial<RecommenderConfig> = {
      version,
      status: 'draft',
      recommendation: {
        hybrid_alpha: hybridAlpha,
        ucb_c: ucbC,
        ucb_gamma: ucbGamma,
        ucb_warm_threshold: ucbWarmThreshold,
        stats_refresh_seconds: statsRefreshSeconds,
        engine_version: engineVersion,
        w_emb: wEmb,
        w_aff: wAff,
        w_pop: wPop,
        fatigue_max: fatigueMax,
        fatigue_k: fatigueK,
        explore_ratio: exploreRatio,
        max_consecutive_category: maxConsecutiveCategory,
      },
      feed: {
        post_gap: postGap,
      },
      change_reason: reason,
    };

    const res = await api.createRecommenderConfigDraft(idToken, newConfig);
    if (res.error) throw new Error(res.error);

    setEditingDraftId(res.data?.id || null);
    setStatusMessage({
      text: `Rascunho salvo com sucesso no Firestore (ID: ${res.data?.id})! Você pode continuar editando antes de ativar.`,
      type: 'success',
    });
    await loadData();
  };

  const handleContinueEditingDraft = (draft: RecommenderConfig) => {
    setEditingDraftId(draft.id);
    setVersionName(draft.version);
    setHybridAlpha(draft.recommendation.hybrid_alpha);
    setUcbC(draft.recommendation.ucb_c);
    setUcbGamma(draft.recommendation.ucb_gamma);
    setUcbWarmThreshold(draft.recommendation.ucb_warm_threshold);
    setStatsRefreshSeconds(draft.recommendation.stats_refresh_seconds);
    setPostGap(draft.feed.post_gap);
    setEngineVersion(draft.recommendation.engine_version === 'v1' ? 'v1' : 'v2');
    setWEmb(draft.recommendation.w_emb ?? 0.45);
    setWAff(draft.recommendation.w_aff ?? 0.30);
    setWPop(draft.recommendation.w_pop ?? 0.25);
    setFatigueMax(draft.recommendation.fatigue_max ?? 0.50);
    setFatigueK(draft.recommendation.fatigue_k ?? 0.40);
    setExploreRatio(draft.recommendation.explore_ratio ?? 0.20);
    setMaxConsecutiveCategory(draft.recommendation.max_consecutive_category ?? 2);
    setStatusMessage({
      text: `Rascunho "${draft.id}" carregado no formulário para edição.`,
      type: 'success',
    });
  };

  const handlePromptActivateOld = (configId: string) => {
    setTargetActivateConfigId(configId);
    setActivateOldModalOpen(true);
  };

  const handleConfirmActivateOld = async (reason: string) => {
    if (!idToken || !targetActivateConfigId) return;
    const res = await api.activateRecommenderConfig(idToken, targetActivateConfigId, reason);
    if (res.error) throw new Error(res.error);

    setStatusMessage({
      text: `Versão ${targetActivateConfigId} ativada com sucesso em produção!`,
      type: 'success',
    });
    await loadData();
  };

  if (loading) {
    return (
      <div style={{ padding: '48px', textAlign: 'center', color: 'var(--text-muted)' }}>
        <RefreshCw size={20} className="spinning" style={{ margin: '0 auto 12px' }} />
        <p style={{ fontSize: '13px' }}>Carregando parâmetros do recomendador online...</p>
      </div>
    );
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px', maxWidth: '1200px' }}>
      {/* Action Header */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '14px' }}>
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <h2 style={{ fontSize: '18px', fontWeight: 700, margin: 0, color: 'var(--text-main)' }}>
              Recomendação & Feed Online (BFF Go)
            </h2>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>
              Motor Principal
            </span>
          </div>
          <p style={{ color: 'var(--text-muted)', fontSize: '13px', marginTop: '4px' }}>
            Calibração em tempo real do ranqueamento multiobjetivo e da cadência de produtos.
          </p>
        </div>
        <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
          {/* Mode Switcher: Simple vs Advanced (A3) */}
          <div style={{
            display: 'flex',
            background: 'var(--bg-elevated)',
            border: '1px solid var(--border-subtle)',
            borderRadius: 'var(--radius-sm)',
            padding: '2px'
          }}>
            <button
              onClick={() => setViewMode('simple')}
              style={{
                background: viewMode === 'simple' ? 'var(--bg-surface)' : 'transparent',
                border: viewMode === 'simple' ? '1px solid var(--border-medium)' : '1px solid transparent',
                borderRadius: 'var(--radius-xs)',
                padding: '4px 10px',
                fontSize: '12px',
                fontWeight: viewMode === 'simple' ? 600 : 500,
                color: viewMode === 'simple' ? 'var(--primary)' : 'var(--text-muted)',
                cursor: 'pointer',
                display: 'flex',
                alignItems: 'center',
                gap: '5px'
              }}
            >
              <Sparkles size={12} />
              Modo Negócio
            </button>
            <button
              onClick={() => setViewMode('advanced')}
              style={{
                background: viewMode === 'advanced' ? 'var(--bg-surface)' : 'transparent',
                border: viewMode === 'advanced' ? '1px solid var(--border-medium)' : '1px solid transparent',
                borderRadius: 'var(--radius-xs)',
                padding: '4px 10px',
                fontSize: '12px',
                fontWeight: viewMode === 'advanced' ? 600 : 500,
                color: viewMode === 'advanced' ? 'var(--primary)' : 'var(--text-muted)',
                cursor: 'pointer',
                display: 'flex',
                alignItems: 'center',
                gap: '5px'
              }}
            >
              <Code2 size={12} />
              Modo Avançado
            </button>
          </div>

          <button onClick={loadData} className="btn btn-secondary">
            <RefreshCw size={14} />
            Atualizar
          </button>
          {hasChanges && (
            <button onClick={handleOpenDiffModal} className="btn btn-primary">
              <Rocket size={14} />
              Revisar & Ativar ({diffs.length})
            </button>
          )}
        </div>
      </div>

      {statusMessage && (
        <div style={{
          padding: '10px 14px',
          borderRadius: 'var(--radius-md)',
          background: statusMessage.type === 'success' ? 'var(--success-bg)' : 'var(--danger-bg)',
          border: `1px solid ${statusMessage.type === 'success' ? 'var(--success-border)' : 'var(--danger-border)'}`,
          color: statusMessage.type === 'success' ? 'var(--success-text)' : 'var(--danger-text)',
          fontSize: '13px',
          fontWeight: 500,
          display: 'flex',
          alignItems: 'center',
          gap: '10px'
        }}>
          {statusMessage.type === 'success' ? <CheckCircle2 size={16} /> : <AlertCircle size={16} />}
          <span>{statusMessage.text}</span>
        </div>
      )}

      {/* Editing Draft Notice (A5) */}
      {editingDraftId && (
        <div style={{
          background: 'rgba(56, 189, 248, 0.08)',
          border: '1px solid rgba(56, 189, 248, 0.3)',
          borderRadius: 'var(--radius-md)',
          padding: '10px 16px',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          fontSize: '13px',
          color: 'var(--text-main)'
        }}>
          <div>
            Editando rascunho existente: <strong>{editingDraftId}</strong> ({versionName})
          </div>
          <button
            onClick={() => {
              setEditingDraftId(null);
              if (activeConfig) {
                setHybridAlpha(activeConfig.recommendation.hybrid_alpha);
                setUcbC(activeConfig.recommendation.ucb_c);
                setUcbGamma(activeConfig.recommendation.ucb_gamma);
                setUcbWarmThreshold(activeConfig.recommendation.ucb_warm_threshold);
                setStatsRefreshSeconds(activeConfig.recommendation.stats_refresh_seconds);
                setPostGap(activeConfig.feed.post_gap);
              }
            }}
            className="btn btn-secondary"
            style={{ fontSize: '11px', padding: '3px 8px' }}
          >
            Voltar para Versão Ativa
          </button>
        </div>
      )}

      {/* Formula helper */}
      <div style={{
        background: 'var(--bg-canvas)',
        border: '1px solid var(--border-subtle)',
        borderRadius: 'var(--radius-sm)',
        padding: '10px 14px',
        fontSize: '12px',
        fontFamily: 'var(--font-mono)',
        color: 'var(--text-muted)'
      }}>
        {engineVersion === 'v2' ? (
          <>
            <strong style={{ color: 'var(--primary)' }}>Equação Ativa — Motor Unificado v2 (Go BFF):</strong><br />
            <code>score_base = w_emb·Sim(hist+sessão) + w_aff·Aff(cat+marca+preço) + w_pop·Pop + ucb_gamma·UCB1 - Fadiga</code><br />
            <code>score_final = score_base × Mult_campanha + Add_campanha</code>
            <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '4px', fontFamily: 'inherit' }}>
              No motor v2, <strong>w_emb</strong>, <strong>w_aff</strong> e <strong>w_pop</strong> comandam o ranking. O campo <em>Hybrid Alpha (α)</em> só é usado se você voltar para o motor v1 legado.
            </div>
          </>
        ) : (
          <>
            <strong style={{ color: 'var(--primary)' }}>Fórmula do Motor v1 Legado (Go BFF):</strong><br />
            <code>score = α · cosine(cliente, produto) + (1 - α) · popularidade + γ · UCB1</code>
            <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '4px', fontFamily: 'inherit' }}>
              No v1 legado, α (hybrid_alpha) equilibra histórico offline vs mais vendidos globais, sem afinidade de sessão em tempo real nem fadiga.
            </div>
          </>
        )}
      </div>

      {/* Active Production Reference Bar */}
      {activeConfig && (
        <div className="glass-panel" style={{ padding: '14px 18px', display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '12px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
            <span className="badge badge-active">Ativa no Go BFF</span>
            <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>
              {activeConfig.id}
            </span>
            <span style={{ fontSize: '12px', color: 'var(--text-dim)' }}>
              ({activeConfig.version})
            </span>
          </div>

          <div style={{ display: 'flex', alignItems: 'center', gap: '16px', fontSize: '12px', color: 'var(--text-muted)' }}>
            <span style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
              <User size={13} color="var(--text-dim)" /> {activeConfig.created_by || 'system'}
            </span>
            <span style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
              <Clock size={13} color="var(--text-dim)" /> {new Date(activeConfig.created_at).toLocaleString('pt-BR')}
            </span>
          </div>
        </div>
      )}

      {/* Risk Alert Banners (A4) */}
      {riskWarnings.length > 0 && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: '8px' }}>
          {riskWarnings.map((w, idx) => (
            <div
              key={idx}
              style={{
                padding: '10px 14px',
                borderRadius: 'var(--radius-sm)',
                background: w.level === 'high' ? 'rgba(239, 68, 68, 0.08)' : 'rgba(245, 158, 11, 0.08)',
                border: `1px solid ${w.level === 'high' ? 'rgba(239, 68, 68, 0.3)' : 'rgba(245, 158, 11, 0.3)'}`,
                display: 'flex',
                alignItems: 'center',
                gap: '10px',
                fontSize: '12px'
              }}
            >
              <AlertTriangle size={15} color={w.level === 'high' ? '#EF4444' : '#F59E0B'} style={{ flexShrink: 0 }} />
              <div>
                <strong style={{ color: w.level === 'high' ? '#F87171' : '#FBBF24', textTransform: 'uppercase', fontSize: '10px', letterSpacing: '0.4px', marginRight: '6px' }}>
                  {w.level === 'high' ? 'Alto Impacto' : 'Médio Impacto'}
                </strong>
                <span style={{ color: 'var(--text-muted)' }}>{w.message}</span>
              </div>
            </div>
          ))}
        </div>
      )}

      {/* Main Parameters Calibration Card */}
      <div className="glass-panel" style={{ padding: '20px' }}>
        <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '18px' }}>
          <div>
            <h3 style={{ fontSize: '14px', fontWeight: 600, margin: 0, display: 'flex', alignItems: 'center', gap: '6px', color: 'var(--text-main)' }}>
              <Sliders size={16} color="var(--primary)" />
              {viewMode === 'simple' ? 'Calibração das Regras de Negócio' : 'Especificação Técnica dos Parâmetros'}
            </h3>
            <span style={{ fontSize: '12px', color: 'var(--text-dim)' }}>
              {viewMode === 'simple'
                ? 'Ajuste os comportamentos do feed usando termos operacionais de fácil compreensão.'
                : 'Variáveis numéricas enviadas diretamente ao runtime Go em São Paulo.'}
            </span>
          </div>

          {hasChanges && (
            <span className="badge badge-draft" style={{ fontSize: '11px' }}>
              {diffs.length} alteração(ões) pendente(s)
            </span>
          )}
        </div>

        <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(340px, 1fr))', gap: '24px' }}>
          {/* Column 1: Personalization & Exploration */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
            <div style={{ borderBottom: '1px solid var(--border-subtle)', paddingBottom: '6px' }}>
              <span style={{ fontSize: '11px', fontWeight: 700, color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px' }}>
                {viewMode === 'simple' ? 'Personalização & Inteligência' : 'Exploração & Pesos Vetoriais'}
              </span>
            </div>

            {/* Hybrid Alpha — hidden when motor v2 is active */}
            {engineVersion === 'v1' && (
              <div>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                    <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                      {viewMode === 'simple'
                        ? 'Personalização vs Mais Vendidos'
                        : 'Hybrid Alpha (α — legado v1)'}
                    </label>
                    <InfoHelp
                      id="hybrid_alpha"
                      openId={openInfoId}
                      onToggle={toggleInfo}
                      text="Usado apenas no motor v1 legado: 0.0 prioriza mais vendidos globais, 1.0 prioriza 100% o histórico do cliente."
                    />
                  </div>
                  <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--primary)', fontWeight: 600, fontSize: '13px' }}>
                    {hybridAlpha}
                  </span>
                </div>
                <input
                  type="range"
                  min="0.0"
                  max="1.0"
                  step="0.01"
                  value={hybridAlpha}
                  onChange={(e) => setHybridAlpha(parseFloat(e.target.value))}
                  style={{ width: '100%', accentColor: 'var(--primary)' }}
                />
                {openInfoId === 'hybrid_alpha' && (
                  <div className="info-popover">
                    Usado apenas no motor v1 legado: <strong>0.0</strong> prioriza mais vendidos globais e <strong>1.0</strong> prioriza 100% o histórico offline do cliente.
                  </div>
                )}
              </div>
            )}

            {/* UCB C */}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                    {viewMode === 'simple' ? 'Força de Descoberta (UCB)' : 'Otimismo Bandit (ucb_c)'}
                  </label>
                  <InfoHelp
                    id="ucb_c"
                    openId={openInfoId}
                    onToggle={toggleInfo}
                    text="Controla o quanto o algoritmo arrisca testar produtos com poucas impressões. 0.0 usa só taxa real de cliques; valores maiores (até 3.0) impulsionam itens pouco vistos."
                  />
                </div>
                <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--primary)', fontWeight: 600, fontSize: '13px' }}>
                  {ucbC}
                </span>
              </div>
              <input
                type="range"
                min="0.0"
                max="3.0"
                step="0.05"
                value={ucbC}
                onChange={(e) => setUcbC(parseFloat(e.target.value))}
                style={{ width: '100%', accentColor: 'var(--primary)' }}
              />
              {openInfoId === 'ucb_c' && (
                <div className="info-popover">
                  Controla o quanto o algoritmo testa produtos com poucas impressões: <strong>0.0</strong> usa só a taxa real de cliques; até <strong>3.0</strong> testa agressivamente itens pouco vistos.
                </div>
              )}
            </div>

            {/* UCB Gamma */}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                    {viewMode === 'simple' ? 'Peso da Exploração UCB1' : 'Peso do Bônus UCB1 (ucb_gamma)'}
                  </label>
                  <InfoHelp
                    id="ucb_gamma"
                    openId={openInfoId}
                    onToggle={toggleInfo}
                    text="Peso multiplicador do bônus UCB1 na equação final. 0.0 desliga o bônus; 1.0 aplica influência máxima."
                  />
                </div>
                <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--primary)', fontWeight: 600, fontSize: '13px' }}>
                  {ucbGamma}
                </span>
              </div>
              <input
                type="range"
                min="0.0"
                max="1.0"
                step="0.01"
                value={ucbGamma}
                onChange={(e) => setUcbGamma(parseFloat(e.target.value))}
                style={{ width: '100%', accentColor: 'var(--primary)' }}
              />
              {openInfoId === 'ucb_gamma' && (
                <div className="info-popover">
                  Peso multiplicador do bônus UCB1 na soma do score: <strong>0.0</strong> desliga a exploração bandit; <strong>1.0</strong> dá influência máxima.
                </div>
              )}
            </div>
          </div>

          {/* Column 2: Pacing & Thresholds */}
          <div style={{ display: 'flex', flexDirection: 'column', gap: '18px' }}>
            <div style={{ borderBottom: '1px solid var(--border-subtle)', paddingBottom: '6px' }}>
              <span style={{ fontSize: '11px', fontWeight: 700, color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px' }}>
                {viewMode === 'simple' ? 'Ritmo de Posts & Atualização' : 'Limiares Operacionais & Pacing'}
              </span>
            </div>

            {/* Post Gap */}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: '4px' }}>
                <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                  {viewMode === 'simple' ? 'Produtos entre cada Post/Review' : 'Post Gap (feed.post_gap)'}
                </label>
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                <input
                  type="number"
                  min="1"
                  max="50"
                  value={postGap}
                  onChange={(e) => setPostGap(parseInt(e.target.value) || 1)}
                  className="input-field"
                  style={{ width: '90px', fontFamily: 'var(--font-mono)', fontSize: '13px' }}
                />
                <span style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                  produtos exibidos antes de intercalar 1 post/review da comunidade
                </span>
              </div>
            </div>

            {/* Warm Threshold */}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: '4px' }}>
                <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                  {viewMode === 'simple' ? 'Limiar de Maturação do Conteúdo' : 'Warm Threshold (ucb_warm_threshold)'}
                </label>
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                <input
                  type="number"
                  min="0"
                  max="1000"
                  value={ucbWarmThreshold}
                  onChange={(e) => setUcbWarmThreshold(parseInt(e.target.value) || 0)}
                  className="input-field"
                  style={{ width: '90px', fontFamily: 'var(--font-mono)', fontSize: '13px' }}
                />
                <span style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                  impressões mínimas para um item deixar de ser tratado como "novo"
                </span>
              </div>
            </div>

            {/* Stats Refresh */}
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: '4px' }}>
                <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)' }}>
                  {viewMode === 'simple' ? 'Intervalo de Recálculo de Métricas' : 'Recálculo Assíncrono (stats_refresh_seconds)'}
                </label>
              </div>
              <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
                <input
                  type="number"
                  min="10"
                  max="86400"
                  value={statsRefreshSeconds}
                  onChange={(e) => setStatsRefreshSeconds(parseInt(e.target.value) || 10)}
                  className="input-field"
                  style={{ width: '90px', fontFamily: 'var(--font-mono)', fontSize: '13px' }}
                />
                <span style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                  segundos entre cada agregação de métricas no banco
                </span>
              </div>
            </div>
          </div>
        </div>

        {/* Motor Unificado v2 Controls */}
        <div style={{ marginTop: '20px', paddingTop: '18px', borderTop: '1px solid var(--border-subtle)' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '14px', flexWrap: 'wrap', gap: '10px' }}>
            <div>
              <h4 style={{ fontSize: '13px', fontWeight: 700, color: 'var(--text-main)', margin: 0 }}>
                Equação Unificada v2 (Backend Go)
              </h4>
              <p style={{ fontSize: '11px', color: 'var(--text-muted)', marginTop: '2px' }}>
                Controla os blocos de Embeddings, Atributos (Categoria/Marca/Preço), Popularidade, Fadiga e Diversidade.
              </p>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <span style={{ fontSize: '11px', color: 'var(--text-dim)', fontWeight: 600 }}>MOTOR ATIVO:</span>
              <select
                value={engineVersion}
                onChange={(e) => setEngineVersion(e.target.value as 'v1' | 'v2')}
                className="input-field"
                style={{ width: '130px', padding: '5px 8px', fontSize: '12px', fontFamily: 'var(--font-mono)' }}
              >
                <option value="v2">v2 (Unificado)</option>
                <option value="v1">v1 (Legado)</option>
              </select>
            </div>
          </div>

          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(240px, 1fr))', gap: '16px' }}>
            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Embeddings / Vetor (w_emb)</span>
                  <InfoHelp id="w_emb" openId={openInfoId} onToggle={toggleInfo} text="Peso da similaridade vetorial (histórico de compras + vetor da sessão atual)." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{wEmb.toFixed(2)}</span>
              </div>
              <input type="range" min="0" max="1" step="0.05" value={wEmb} onChange={(e) => setWEmb(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'w_emb' && (
                <div className="info-popover">Peso da similaridade vetorial (mistura do histórico de compras + vetor atualizado em tempo real na sessão).</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Atributos / Marca (w_aff)</span>
                  <InfoHelp id="w_aff" openId={openInfoId} onToggle={toggleInfo} text="Peso da afinidade explícita por categoria, palavras/marcas curtidas e faixa de preço." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{wAff.toFixed(2)}</span>
              </div>
              <input type="range" min="0" max="1" step="0.05" value={wAff} onChange={(e) => setWAff(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'w_aff' && (
                <div className="info-popover">Peso da afinidade explícita por categoria escolhida, palavras/marcas curtidas e faixa de preço.</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Popularidade Global (w_pop)</span>
                  <InfoHelp id="w_pop" openId={openInfoId} onToggle={toggleInfo} text="Peso dos produtos mais vendidos/populares da Bemol (ajuda no cold-start)." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{wPop.toFixed(2)}</span>
              </div>
              <input type="range" min="0" max="1" step="0.05" value={wPop} onChange={(e) => setWPop(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'w_pop' && (
                <div className="info-popover">Peso dos produtos mais vendidos/populares da Bemol — útil para reforçar itens de alto giro e cold-start.</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Teto de Fadiga (fatigue_max)</span>
                  <InfoHelp id="fatigue_max" openId={openInfoId} onToggle={toggleInfo} text="Desconto máximo aplicado no score quando um produto já apareceu várias vezes sem clique." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{fatigueMax.toFixed(2)}</span>
              </div>
              <input type="range" min="0" max="1.5" step="0.05" value={fatigueMax} onChange={(e) => setFatigueMax(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'fatigue_max' && (
                <div className="info-popover">Desconto máximo subtraído do score quando o mesmo produto já apareceu várias vezes para o usuário sem gerar clique.</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Velocidade Fadiga (fatigue_k)</span>
                  <InfoHelp id="fatigue_k" openId={openInfoId} onToggle={toggleInfo} text="Quanto maior, mais rápido o produto cai após a 1ª ou 2ª exibição sem clique." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{fatigueK.toFixed(2)}</span>
              </div>
              <input type="range" min="0.05" max="1.5" step="0.05" value={fatigueK} onChange={(e) => setFatigueK(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'fatigue_k' && (
                <div className="info-popover">Quanto maior o valor, mais rápido um produto perde pontuação logo após a 1ª ou 2ª exibição sem interação.</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Exploração (explore_ratio)</span>
                  <InfoHelp id="explore_ratio" openId={openInfoId} onToggle={toggleInfo} text="Percentual de vagas na janela reservado para descoberta fora da bolha." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{Math.round(exploreRatio * 100)}%</span>
              </div>
              <input type="range" min="0" max="0.5" step="0.05" value={exploreRatio} onChange={(e) => setExploreRatio(parseFloat(e.target.value))} style={{ width: '100%' }} />
              {openInfoId === 'explore_ratio' && (
                <div className="info-popover">Percentual de posições em cada janela reservado para itens fora da bolha atual, evitando repetição excessiva.</div>
              )}
            </div>

            <div>
              <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: '6px', fontSize: '12px' }}>
                <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                  <span style={{ fontWeight: 600 }}>Anti-Monotonia (máx. seguidos)</span>
                  <InfoHelp id="max_cat" openId={openInfoId} onToggle={toggleInfo} text="Limite máximo de produtos da mesma categoria em sequência no feed." />
                </div>
                <span className="font-mono" style={{ color: 'var(--primary)', fontWeight: 600 }}>{maxConsecutiveCategory}</span>
              </div>
              <input
                type="number"
                min="1"
                max="10"
                value={maxConsecutiveCategory}
                onChange={(e) => setMaxConsecutiveCategory(parseInt(e.target.value) || 2)}
                className="input-field"
                style={{ width: '90px', fontFamily: 'var(--font-mono)', fontSize: '13px' }}
              />
              {openInfoId === 'max_cat' && (
                <div className="info-popover">Limite máximo de produtos da mesma categoria exibidos um logo atrás do outro no feed.</div>
              )}
            </div>
          </div>
        </div>

        {/* Parameter Calibration Simulator (Current Active vs Draft Sliders) */}
        <div style={{ marginTop: '22px', paddingTop: '18px', borderTop: '1px solid var(--border-subtle)', display: 'flex', flexDirection: 'column', gap: '14px' }}>
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: '12px' }}>
            <div>
              <h4 style={{ fontSize: '13px', fontWeight: 700, color: 'var(--text-main)', margin: 0 }}>
                Simulador de Parâmetros (Atual em Produção vs. Seus Ajustes)
              </h4>
              <p style={{ fontSize: '11px', color: 'var(--text-muted)', marginTop: '2px' }}>
                Teste como os novos pesos alteram o ranking real antes de ativar (deixe ID_CLIENTE vazio para simular cold-start).
              </p>
            </div>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <input
                type="text"
                placeholder="ID_CLIENTE (vazio = cold-start)"
                value={simClientId}
                onChange={(e) => setSimClientId(e.target.value)}
                className="input-field"
                style={{ width: '200px', fontSize: '12px', padding: '6px 10px' }}
              />
              <input
                type="number"
                min={3}
                max={30}
                value={simK}
                onChange={(e) => setSimK(parseInt(e.target.value) || 10)}
                className="input-field"
                style={{ width: '70px', fontSize: '12px', padding: '6px 8px' }}
              />
              <button
                type="button"
                disabled={simLoading}
                onClick={() => void handleSimulateParams()}
                className="btn btn-secondary"
                style={{ fontSize: '12px', padding: '6px 12px' }}
              >
                <Play size={13} />
                {simLoading ? 'Simulando...' : 'Simular Ajustes'}
              </button>
            </div>
          </div>

          {simError && (
            <div style={{ fontSize: '12px', color: 'var(--danger-text)' }}>{simError}</div>
          )}

          {simResult && (
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '14px' }}>
              <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 'var(--radius-sm)', padding: '12px' }}>
                <div style={{ fontSize: '11px', fontWeight: 700, color: 'var(--text-muted)', marginBottom: '8px', textTransform: 'uppercase' }}>
                  Atual em Produção
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                  {simResult.baseline.map((item, idx) => (
                    <div key={item.product_id} style={{ display: 'flex', justifyContent: 'space-between', gap: '8px', padding: '6px 8px', background: 'var(--bg-canvas)', borderRadius: 'var(--radius-xs)', fontSize: '12px' }}>
                      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        <strong>#{idx + 1}</strong> {item.name}
                      </span>
                      <span className="font-mono" style={{ color: 'var(--text-dim)', flexShrink: 0 }}>
                        {item.score.toFixed(3)}
                      </span>
                    </div>
                  ))}
                </div>
              </div>

              <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 'var(--radius-sm)', padding: '12px' }}>
                <div style={{ fontSize: '11px', fontWeight: 700, color: 'var(--primary)', marginBottom: '8px', textTransform: 'uppercase' }}>
                  Com Seus Novos Parâmetros
                </div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                  {simResult.with_rule.map((item) => (
                    <div key={item.product_id} style={{ display: 'flex', justifyContent: 'space-between', gap: '8px', padding: '6px 8px', background: 'var(--bg-canvas)', borderRadius: 'var(--radius-xs)', fontSize: '12px' }}>
                      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        <strong>#{item.rank_with_rule}</strong> {item.name}
                      </span>
                      <div style={{ display: 'flex', alignItems: 'center', gap: '6px', flexShrink: 0 }}>
                        {item.rank_delta > 0 && (
                          <span style={{ color: 'var(--success-text)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                            <ArrowUpRight size={12} />+{item.rank_delta}
                          </span>
                        )}
                        {item.rank_delta < 0 && (
                          <span style={{ color: 'var(--danger-text)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                            <ArrowDownRight size={12} />{item.rank_delta}
                          </span>
                        )}
                        {item.rank_delta === 0 && (
                          <span style={{ color: 'var(--text-dim)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                            <Minus size={11} />
                          </span>
                        )}
                        <span className="font-mono" style={{ color: 'var(--text-secondary)', fontSize: '11px' }}>
                          {item.score_with_rule.toFixed(3)}
                        </span>
                      </div>
                    </div>
                  ))}
                </div>
              </div>
            </div>
          )}
        </div>

        {/* Workflow Action Bar (A5) */}
        <div style={{
          marginTop: '22px',
          paddingTop: '16px',
          borderTop: '1px solid var(--border-subtle)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          flexWrap: 'wrap',
          gap: '14px'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flex: 1, minWidth: '260px' }}>
            <span style={{ fontSize: '12px', color: 'var(--text-muted)', whiteSpace: 'nowrap' }}>
              Identificador da Versão:
            </span>
            <input
              type="text"
              placeholder="ex: rec_v1.2_natal"
              value={versionName}
              onChange={(e) => setVersionName(e.target.value)}
              className="input-field"
              style={{ fontSize: '12px', padding: '5px 10px' }}
            />
          </div>

          <div style={{ display: 'flex', gap: '8px' }}>
            <button
              onClick={() => setSaveDraftModalOpen(true)}
              className="btn btn-secondary"
            >
              <Save size={13} />
              Salvar como Rascunho
            </button>
            <button
              onClick={handleOpenDiffModal}
              disabled={!hasChanges}
              className="btn btn-primary"
            >
              <Rocket size={13} />
              Revisar & Ativar no Go ({diffs.length})
            </button>
          </div>
        </div>
      </div>

      {/* Versions List Table */}
      {configsList.length > 0 && (
        <div className="glass-panel" style={{ overflow: 'hidden' }}>
          <div style={{ padding: '14px 18px', borderBottom: '1px solid var(--border-subtle)', display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <h4 style={{ fontSize: '13px', fontWeight: 600, margin: 0, display: 'flex', alignItems: 'center', gap: '6px', color: 'var(--text-main)' }}>
              <Layers size={14} color="var(--primary)" />
              Versões no Firestore ({configsList.length})
            </h4>
            <span style={{ fontSize: '11px', color: 'var(--text-dim)' }}>
              Histórico com opção de continuar editando rascunhos ou ativar
            </span>
          </div>

          <table className="admin-table">
            <thead>
              <tr>
                <th>ID da Configuração</th>
                <th>Status</th>
                <th>Parâmetros Principais</th>
                <th>Criado por</th>
                <th>Data</th>
                <th style={{ textAlign: 'right' }}>Ação</th>
              </tr>
            </thead>
            <tbody>
              {configsList.map((cfg) => {
                const isActive = cfg.id === activeConfig?.id || cfg.status === 'active';
                const isDraft = cfg.status === 'draft';
                return (
                  <tr key={cfg.id}>
                    <td>
                      <span style={{ fontFamily: 'var(--font-mono)', fontWeight: 600, color: 'var(--text-main)' }}>{cfg.id}</span>
                      {cfg.change_reason && (
                        <div style={{ fontSize: '11px', color: 'var(--text-dim)', marginTop: '2px' }}>
                          "{cfg.change_reason}"
                        </div>
                      )}
                    </td>
                    <td>
                      <span className={`badge ${isActive ? 'badge-active' : isDraft ? 'badge-draft' : 'badge-archived'}`}>
                        {isActive ? 'Ativa' : cfg.status}
                      </span>
                    </td>
                    <td style={{ fontSize: '12px', fontFamily: 'var(--font-mono)', color: 'var(--text-muted)' }}>
                      Alpha: {cfg.recommendation.hybrid_alpha} | UCB C: {cfg.recommendation.ucb_c} | Gap: {cfg.feed.post_gap}
                    </td>
                    <td style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                      {cfg.created_by || 'system'}
                    </td>
                    <td style={{ fontSize: '11px', color: 'var(--text-dim)', fontFamily: 'var(--font-mono)' }}>
                      {new Date(cfg.created_at).toLocaleDateString('pt-BR')}
                    </td>
                    <td style={{ textAlign: 'right' }}>
                      <div style={{ display: 'flex', justifyContent: 'flex-end', gap: '6px' }}>
                        {isDraft && (
                          <button
                            onClick={() => handleContinueEditingDraft(cfg)}
                            className="btn btn-secondary btn-sm"
                            title="Carregar este rascunho no editor"
                          >
                            <FileEdit size={12} />
                            Continuar Editando
                          </button>
                        )}
                        {!isActive && (
                          <button
                            onClick={() => handlePromptActivateOld(cfg.id)}
                            className="btn btn-primary btn-sm"
                          >
                            <Rocket size={12} />
                            Ativar
                          </button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}

      {/* Diff Review Modal */}
      <DiffModal
        isOpen={diffModalOpen}
        onClose={() => setDiffModalOpen(false)}
        onConfirm={handleConfirmActivation}
        title="Revisão de Alterações — Recomendador & Feed"
        subtitle="Confira o antes e depois antes de ativar a nova versão no runtime Go em produção."
        diffs={pendingDiffs}
        confirmButtonText="Confirmar & Ativar no Backend Go"
      />

      {/* Save Draft Modal (A6) */}
      <PromptModal
        isOpen={saveDraftModalOpen}
        onClose={() => setSaveDraftModalOpen(false)}
        onConfirm={handleConfirmSaveDraft}
        title="Salvar Rascunho no Firestore"
        description="Salve a configuração atual sem afetar a produção. Você poderá continuar editando mais tarde."
        label="Descrição / Motivo do Rascunho"
        placeholder="Ex: Rascunho de teste para campanha de pós-natal"
        confirmText="Salvar Rascunho"
      />

      {/* Activate Old Version Modal (A6, A7) */}
      <PromptModal
        isOpen={activateOldModalOpen}
        onClose={() => setActivateOldModalOpen(false)}
        onConfirm={handleConfirmActivateOld}
        title={`Ativar Versão Anterior: ${targetActivateConfigId}`}
        description="Atenção: Esta ação substituirá a configuração vigente em produção no BFF Go."
        label="Justificativa Operacional para Ativação"
        placeholder="Ex: Reativação da versão homologada anterior devido a anomalia"
        confirmText="Ativar em Produção"
        isDangerous={true}
      />
    </div>
  );
};
