import React, { useState, useEffect, useCallback } from 'react';
import { useAuth } from '../context/useAuth';
import { api } from '../services/api';
import type { AuditLog, RecommenderConfig } from '../types';
import { 
  History, 
  RotateCcw, 
  RefreshCw, 
  CheckCircle2, 
  User, 
  AlertCircle,
  FileText,
  ChevronDown,
  ChevronUp,
  Layers
} from 'lucide-react';
import { PromptModal } from './PromptModal';

export const AuditView: React.FC = () => {
  const { idToken } = useAuth();
  const [logs, setLogs] = useState<AuditLog[]>([]);
  const [configs, setConfigs] = useState<RecommenderConfig[]>([]);
  const [loading, setLoading] = useState(true);
  const [rollingBackId, setRollingBackId] = useState<string | null>(null);
  const [expandedLogId, setExpandedLogId] = useState<string | null>(null);
  const [feedback, setFeedback] = useState<{ text: string; type: 'success' | 'error' } | null>(null);
  const [rollbackModalOpen, setRollbackModalOpen] = useState(false);
  const [targetRollback, setTargetRollback] = useState<{ id: string; version: string } | null>(null);

  const loadData = useCallback(async () => {
    if (!idToken) return;
    setFeedback(null);
    try {
      const [logsRes, configsRes] = await Promise.all([
        api.getAuditLogs(idToken),
        api.listRecommenderConfigs(idToken),
      ]);

      if (logsRes.data) {
        setLogs(logsRes.data);
      }
      if (configsRes.data) {
        setConfigs(configsRes.data);
      }
    } catch (err) {
      console.error('Erro ao carregar auditoria:', err);
    } finally {
      setLoading(false);
    }
  }, [idToken]);

  useEffect(() => {
    loadData();
  }, [loadData]);

  const handlePromptRollback = (configId: string, versionName: string) => {
    setTargetRollback({ id: configId, version: versionName });
    setRollbackModalOpen(true);
  };

  const handleConfirmRollback = async (reason: string) => {
    if (!idToken || !targetRollback) return;
    setRollingBackId(targetRollback.id);
    setFeedback(null);
    try {
      const res = await api.rollbackRecommenderConfig(idToken, targetRollback.id, reason);
      if (res.error) throw new Error(res.error);

      setFeedback({
        text: `Reversão atômica concluída com sucesso! Configuração ${targetRollback.version} agora está ativa no Go BFF.`,
        type: 'success',
      });
      await loadData();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Falha no rollback';
      setFeedback({ text: msg, type: 'error' });
    } finally {
      setRollingBackId(null);
      setTargetRollback(null);
    }
  };

  const toggleExpand = (id: string) => {
    setExpandedLogId(expandedLogId === id ? null : id);
  };

  const getActionBadge = (action: string) => {
    switch (action) {
      case 'activate':
        return <span className="badge badge-active">Ativação</span>;
      case 'rollback':
        return <span className="badge badge-draft" style={{ color: '#F59E0B', borderColor: 'rgba(245, 158, 11, 0.4)' }}>Rollback</span>;
      case 'update_weights':
        return <span className="badge badge-archived">Pesos Legado</span>;
      case 'merch_create':
        return <span className="badge badge-active">Nova Campanha</span>;
      case 'merch_update':
        return <span className="badge badge-draft" style={{ color: '#38BDF8', borderColor: 'rgba(56, 189, 248, 0.4)' }}>Edição Campanha</span>;
      case 'merch_delete':
        return <span className="badge badge-draft" style={{ color: '#EF4444', borderColor: 'rgba(239, 68, 68, 0.4)' }}>Remoção Campanha</span>;
      case 'create_draft':
        return <span className="badge badge-draft">Rascunho</span>;
      default:
        return <span className="badge badge-archived">{action}</span>;
    }
  };

  if (loading) {
    return (
      <div style={{ padding: '48px', textAlign: 'center', color: 'var(--text-muted)' }}>
        <RefreshCw size={20} className="spinning" style={{ margin: '0 auto 12px' }} />
        <p style={{ fontSize: '13px' }}>Carregando trilha de auditoria e histórico de versões...</p>
      </div>
    );
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px', maxWidth: '1280px' }}>
      {/* Header */}
      <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: '16px' }}>
        <div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <h3 style={{ fontSize: '18px', fontWeight: 700, letterSpacing: '-0.3px', margin: 0 }}>
              Trilha de Auditoria & Reversão
            </h3>
            <span className="badge badge-active" style={{ fontSize: '10px' }}>
              Histórico Imutável
            </span>
          </div>
          <p style={{ color: 'var(--text-muted)', fontSize: '13px', marginTop: '4px' }}>
            Registro de todas as publicações com autoria, diffs detalhados e reversão em 1 clique.
          </p>
        </div>
        <button onClick={loadData} className="btn btn-secondary">
          <RefreshCw size={14} />
          Atualizar Histórico
        </button>
      </div>

      {feedback && (
        <div style={{
          padding: '10px 14px',
          borderRadius: 'var(--radius-md)',
          background: feedback.type === 'success' ? 'var(--success-bg)' : 'var(--danger-bg)',
          border: `1px solid ${feedback.type === 'success' ? 'var(--success-border)' : 'var(--danger-border)'}`,
          color: feedback.type === 'success' ? 'var(--success-text)' : 'var(--danger-text)',
          fontSize: '13px',
          fontWeight: 500,
          display: 'flex',
          alignItems: 'center',
          gap: '10px'
        }}>
          {feedback.type === 'success' ? <CheckCircle2 size={16} /> : <AlertCircle size={16} />}
          <span>{feedback.text}</span>
        </div>
      )}

      {/* Available Versions for Direct Rollback */}
      <div className="glass-panel" style={{ padding: '16px 20px' }}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '14px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <RotateCcw size={16} color="var(--primary)" />
            <h4 style={{ fontSize: '14px', fontWeight: 600, margin: 0 }}>
              Versões Disponíveis para Reversão ({configs.length})
            </h4>
          </div>
          <span style={{ fontSize: '12px', color: 'var(--text-dim)' }}>
            Tempo de convergência de rollback: ~30s
          </span>
        </div>

        {configs.length === 0 ? (
          <div style={{ padding: '24px', textAlign: 'center', color: 'var(--text-muted)', fontSize: '13px' }}>
            Nenhuma versão armazenada encontrada no Firestore.
          </div>
        ) : (
          <table className="admin-table">
            <thead>
              <tr>
                <th style={{ width: '22%' }}>Identificador / Versão</th>
                <th style={{ width: '12%' }}>Status</th>
                <th style={{ width: '34%' }}>Especificação Resumida</th>
                <th style={{ width: '20%' }}>Motivo Registrado</th>
                <th style={{ width: '12%', textAlign: 'right' }}>Ação</th>
              </tr>
            </thead>
            <tbody>
              {configs.map((c) => {
                const isActive = c.status === 'active';
                return (
                  <tr key={c.id}>
                    <td>
                      <div style={{ fontWeight: 600, fontSize: '13px', color: 'var(--text-main)' }}>{c.id}</div>
                      <div style={{ fontSize: '11px', fontFamily: 'var(--font-mono)', color: 'var(--text-dim)' }}>
                        tag: {c.version}
                      </div>
                    </td>
                    <td>
                      <span className={`badge ${isActive ? 'badge-active' : c.status === 'draft' ? 'badge-draft' : 'badge-archived'}`}>
                        {isActive ? 'Ativa (Produção)' : c.status}
                      </span>
                    </td>
                    <td style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                      Alpha: <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>{c.recommendation.hybrid_alpha}</span> • UCB C: <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>{c.recommendation.ucb_c}</span> • Warm: <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>{c.recommendation.ucb_warm_threshold}</span> • Gap: <span style={{ fontFamily: 'var(--font-mono)', color: 'var(--text-main)' }}>{c.feed.post_gap}</span>
                    </td>
                    <td style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                      {c.change_reason ? `"${c.change_reason}"` : <span style={{ color: 'var(--text-dim)' }}>—</span>}
                    </td>
                    <td style={{ textAlign: 'right' }}>
                      {isActive ? (
                        <span style={{ fontSize: '11px', color: 'var(--success-text)', fontWeight: 600 }}>Ativa</span>
                      ) : (
                        <button
                          onClick={() => handlePromptRollback(c.id, `${c.id} (${c.version})`)}
                          disabled={rollingBackId === c.id}
                          className="btn btn-secondary"
                          style={{ fontSize: '11px', padding: '4px 10px' }}
                        >
                          <RotateCcw size={12} />
                          {rollingBackId === c.id ? 'Revertendo...' : 'Restaurar'}
                        </button>
                      )}
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        )}
      </div>

      {/* Audit Log Trail */}
      <div className="glass-panel" style={{ padding: '16px 20px' }}>
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '14px' }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <History size={16} color="var(--primary)" />
            <h4 style={{ fontSize: '14px', fontWeight: 600, margin: 0 }}>
              Eventos de Publicação & Alteração ({logs.length})
            </h4>
          </div>
          <span style={{ fontSize: '12px', color: 'var(--text-dim)' }}>
            Autoria e carimbo temporal rastreados via Firebase Auth
          </span>
        </div>

        {logs.length === 0 ? (
          <div style={{ padding: '32px', textAlign: 'center', color: 'var(--text-muted)', fontSize: '13px' }}>
            Nenhum evento registrado ainda. Todas as publicações e reversões futuras aparecerão aqui.
          </div>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
            {logs.map((log) => {
              const isExpanded = expandedLogId === log.id;
              const hasDiff = log.diff && Object.keys(log.diff).length > 0;

              return (
                <div
                  key={log.id}
                  style={{
                    background: 'var(--bg-surface)',
                    border: '1px solid var(--border-subtle)',
                    borderRadius: 'var(--radius-md)',
                    padding: '14px 16px',
                    transition: 'border-color 0.15s'
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '12px' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '12px' }}>
                      <div style={{
                        width: '32px',
                        height: '32px',
                        borderRadius: 'var(--radius-sm)',
                        background: 'var(--bg-elevated)',
                        border: '1px solid var(--border-subtle)',
                        display: 'flex',
                        alignItems: 'center',
                        justifyContent: 'center',
                        color: 'var(--text-muted)'
                      }}>
                        <Layers size={16} />
                      </div>
                      <div>
                        <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                          {getActionBadge(log.action)}
                          <span style={{ fontSize: '13px', fontWeight: 600, color: 'var(--text-main)' }}>
                            ID: <span style={{ fontFamily: 'var(--font-mono)' }}>{log.config_id}</span>
                          </span>
                        </div>
                        <div style={{ fontSize: '12px', color: 'var(--text-muted)', display: 'flex', gap: '12px', marginTop: '3px' }}>
                          <span style={{ display: 'flex', alignItems: 'center', gap: '4px' }}>
                            <User size={12} color="var(--text-dim)" /> {log.actor_email || log.actor_uid || 'system'}
                          </span>
                          <span>•</span>
                          <span style={{ fontFamily: 'var(--font-mono)' }}>
                            {new Date(log.timestamp).toLocaleString('pt-BR')}
                          </span>
                          {log.previous_config_id && (
                            <>
                              <span>•</span>
                              <span style={{ color: 'var(--text-dim)' }}>
                                Origem: {log.previous_config_id}
                              </span>
                            </>
                          )}
                        </div>
                      </div>
                    </div>

                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
                      {hasDiff && (
                        <button
                          onClick={() => toggleExpand(log.id)}
                          className="btn btn-secondary"
                          style={{ fontSize: '11px', padding: '4px 10px' }}
                        >
                          <FileText size={12} />
                          {isExpanded ? 'Ocultar Diff' : 'Ver Diff'}
                          {isExpanded ? <ChevronUp size={12} /> : <ChevronDown size={12} />}
                        </button>
                      )}
                      {log.previous_config_id && (
                        <button
                          onClick={() => handlePromptRollback(log.previous_config_id!, log.previous_config_id!)}
                          disabled={rollingBackId === log.previous_config_id}
                          className="btn btn-secondary"
                          style={{ fontSize: '11px', padding: '4px 10px' }}
                        >
                          <RotateCcw size={12} />
                          Reverter para esta
                        </button>
                      )}
                    </div>
                  </div>

                  {/* Change Reason Note */}
                  {log.change_reason && (
                    <div style={{
                      marginTop: '10px',
                      padding: '6px 10px',
                      borderRadius: 'var(--radius-sm)',
                      background: 'rgba(255, 255, 255, 0.02)',
                      border: '1px solid var(--border-subtle)',
                      fontSize: '12px',
                      color: 'var(--text-muted)'
                    }}>
                      <strong style={{ color: 'var(--text-main)' }}>Justificativa:</strong> <em>"{log.change_reason}"</em>
                    </div>
                  )}

                  {/* Expanded JSON diff viewer */}
                  {isExpanded && log.diff && (
                    <div style={{ marginTop: '10px' }}>
                      <pre style={{
                        background: 'var(--bg-canvas)',
                        border: '1px solid var(--border-subtle)',
                        borderRadius: 'var(--radius-sm)',
                        padding: '10px 12px',
                        fontSize: '11px',
                        fontFamily: 'var(--font-mono)',
                        color: 'var(--primary)',
                        overflowX: 'auto',
                        maxHeight: '220px',
                        margin: 0
                      }}>
                        {JSON.stringify(log.diff, null, 2)}
                      </pre>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {/* Rollback Prompt Modal (A6, A7) */}
      <PromptModal
        isOpen={rollbackModalOpen}
        onClose={() => setRollbackModalOpen(false)}
        onConfirm={handleConfirmRollback}
        title={`Reverter para a Versão: ${targetRollback?.version || targetRollback?.id}`}
        description="Esta ação ativará atomicamente a versão selecionada no BFF Go em produção com tempo de convergência de ~30s."
        label="Motivo da Reversão Operacional"
        placeholder="Ex: Rollback emergencial após identificação de degradação de conversão"
        confirmText="Confirmar Reversão (Rollback)"
        isDangerous={true}
      />
    </div>
  );
};
