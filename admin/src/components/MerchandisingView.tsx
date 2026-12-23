import React, { useState, useEffect, useCallback } from 'react';
import { useAuth } from '../context/useAuth';
import { api } from '../services/api';
import type {
  MerchMode,
  MerchandisingRule,
  MerchRuleWithStats,
  MerchPreviewResponse,
} from '../types';
import {
  Plus,
  Trash2,
  Play,
  RefreshCw,
  Tag,
  ShieldAlert,
  ArrowUpRight,
  ArrowDownRight,
  Minus,
  CheckCircle2,
  Power,
} from 'lucide-react';

function splitCsv(raw: string): string[] {
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => s.length > 0);
}

const MODE_LABELS: Record<MerchMode, string> = {
  boost: 'Boost Proporcional',
  slot_quota: 'Slot Garantido (1 a cada N)',
  pin: 'Destaque / Pin',
  block: 'Ocultar / Bloquear',
};

export const MerchandisingView: React.FC = () => {
  const { idToken } = useAuth();
  const authToken = idToken || '';
  const [rules, setRules] = useState<MerchRuleWithStats[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string | null>(null);

  // Create form state
  const [name, setName] = useState('');
  const [mode, setMode] = useState<MerchMode>('boost');
  const [multiplier, setMultiplier] = useState(1.4);
  const [additive, setAdditive] = useState(0.0);
  const [quotaEveryN, setQuotaEveryN] = useState(6);
  const [priority, setPriority] = useState(10);
  const [tokensInput, setTokensInput] = useState('');
  const [categoriesInput, setCategoriesInput] = useState('');
  const [skusInput, setSkusInput] = useState('');
  const [priceMin, setPriceMin] = useState('');
  const [priceMax, setPriceMax] = useState('');
  const [changeReason, setChangeReason] = useState('');

  // Simulator state
  const [simClientId, setSimClientId] = useState('131');
  const [simK, setSimK] = useState(10);
  const [simLoading, setSimLoading] = useState(false);
  const [simResult, setSimResult] = useState<MerchPreviewResponse | null>(null);
  const [simError, setSimError] = useState<string | null>(null);

  const loadRules = useCallback(async () => {
    setLoading(true);
    setError(null);
    const res = await api.listMerchandisingRules(authToken);
    if (res.error) {
      setError(res.error);
    } else if (res.data) {
      setRules(res.data.rules || []);
    }
    setLoading(false);
  }, [authToken]);

  useEffect(() => {
    void loadRules();
  }, [loadRules]);

  const buildDraftRule = (): Partial<MerchandisingRule> => {
    const pMin = priceMin.trim() !== '' ? Number(priceMin) : null;
    const pMax = priceMax.trim() !== '' ? Number(priceMax) : null;
    return {
      name: name.trim(),
      active: true,
      priority,
      change_reason: changeReason.trim() || 'Regra criada via Admin Web',
      target: {
        tokens: splitCsv(tokensInput),
        categories: splitCsv(categoriesInput),
        product_ids: splitCsv(skusInput),
        price_min: pMin !== null && !Number.isNaN(pMin) ? pMin : undefined,
        price_max: pMax !== null && !Number.isNaN(pMax) ? pMax : undefined,
      },
      action: {
        mode,
        multiplier: mode === 'block' ? 0 : multiplier,
        additive,
        quota_every_n: mode === 'slot_quota' ? quotaEveryN : 0,
      },
    };
  };

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    setError(null);
    setSuccessMsg(null);

    const res = await api.createMerchandisingRule(authToken, buildDraftRule());
    if (res.error) {
      setError(res.error);
    } else {
      setSuccessMsg(`Campanha "${name.trim()}" ativada com sucesso.`);
      setName('');
      setTokensInput('');
      setCategoriesInput('');
      setSkusInput('');
      setPriceMin('');
      setPriceMax('');
      setChangeReason('');
      await loadRules();
    }
    setSaving(false);
  };

  const handleToggleActive = async (rule: MerchRuleWithStats) => {
    const res = await api.updateMerchandisingRule(authToken, rule.id, {
      ...rule,
      active: !rule.active,
      change_reason: !rule.active ? 'Reativada pelo Admin' : 'Pausada pelo Admin',
    });
    if (res.error) {
      setError(res.error);
    } else {
      await loadRules();
    }
  };

  const handleDelete = async (rule: MerchRuleWithStats) => {
    const res = await api.deleteMerchandisingRule(authToken, rule.id);
    if (res.error) {
      setError(res.error);
    } else {
      await loadRules();
    }
  };

  const handleSimulate = async (useDraftForm: boolean) => {
    setSimLoading(true);
    setSimError(null);
    const payload: { client_id: string; k: number; rule?: Partial<MerchandisingRule> } = {
      client_id: simClientId.trim(),
      k: simK,
    };
    if (useDraftForm && name.trim()) {
      payload.rule = buildDraftRule();
    }
    const res = await api.previewMerchandising(authToken, payload);
    if (res.error) {
      setSimError(res.error);
      setSimResult(null);
    } else if (res.data) {
      setSimResult(res.data);
    }
    setSimLoading(false);
  };

  const inputStyle: React.CSSProperties = {
    width: '100%',
    padding: '8px 10px',
    borderRadius: 'var(--radius-sm)',
    border: '1px solid var(--border-muted)',
    background: 'var(--bg-input)',
    color: 'var(--text-primary)',
    fontSize: '13px',
  };

  const labelStyle: React.CSSProperties = {
    display: 'block',
    fontSize: '11px',
    fontWeight: 600,
    color: 'var(--text-secondary)',
    marginBottom: '5px',
    textTransform: 'uppercase',
    letterSpacing: '0.04em',
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: '20px' }}>
      {/* Header Banner */}
      <div
        className="panel"
        style={{
          padding: '18px 22px',
          borderRadius: 'var(--radius-lg)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: '16px',
        }}
      >
        <div>
          <h2 style={{ fontSize: '16px', fontWeight: 700, color: 'var(--text-primary)' }}>
            Campanhas & Regras Comerciais (v2)
          </h2>
          <p style={{ fontSize: '12px', color: 'var(--text-secondary)', marginTop: '3px' }}>
            Promova marcas, linhas, categorias ou SKUs específicos em tempo real via Snapshot Listener (efeito &lt; 1s no BFF Go).
          </p>
        </div>
        <button
          type="button"
          onClick={() => void loadRules()}
          disabled={loading}
          style={{
            display: 'flex',
            alignItems: 'center',
            gap: '6px',
            padding: '8px 12px',
            borderRadius: 'var(--radius-sm)',
            border: '1px solid var(--border-muted)',
            background: 'var(--bg-surface-elevated)',
            color: 'var(--text-primary)',
            cursor: 'pointer',
            fontSize: '12px',
            fontWeight: 600,
          }}
        >
          <RefreshCw size={14} />
          Atualizar
        </button>
      </div>

      {error && (
        <div
          style={{
            padding: '12px 16px',
            borderRadius: 'var(--radius-md)',
            background: 'var(--danger-subtle)',
            border: '1px solid var(--danger-border)',
            color: 'var(--danger)',
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
          }}
        >
          <ShieldAlert size={16} />
          <span>{error}</span>
        </div>
      )}

      {successMsg && (
        <div
          style={{
            padding: '12px 16px',
            borderRadius: 'var(--radius-md)',
            background: 'var(--success-subtle)',
            border: '1px solid var(--success-border)',
            color: 'var(--success)',
            display: 'flex',
            alignItems: 'center',
            gap: '8px',
          }}
        >
          <CheckCircle2 size={16} />
          <span>{successMsg}</span>
        </div>
      )}

      {/* Grid: Form + Active Rules */}
      <div style={{ display: 'grid', gridTemplateColumns: '1fr 1.2fr', gap: '20px', alignItems: 'start' }}>
        {/* Create Rule Form */}
        <form
          onSubmit={handleCreate}
          className="panel"
          style={{ padding: '20px', borderRadius: 'var(--radius-lg)', display: 'flex', flexDirection: 'column', gap: '14px' }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', marginBottom: '2px' }}>
            <Plus size={16} color="var(--primary)" />
            <h3 style={{ fontSize: '14px', fontWeight: 700 }}>Nova Regra Comercial</h3>
          </div>

          <div>
            <label style={labelStyle}>Nome da Campanha</label>
            <input
              style={inputStyle}
              placeholder="Ex: Semana Samsung +40%"
              value={name}
              onChange={(e) => setName(e.target.value)}
              required
            />
          </div>

          <div style={{ display: 'grid', gridTemplateColumns: '1.4fr 1fr', gap: '12px' }}>
            <div>
              <label style={labelStyle}>Modo de Ação</label>
              <select
                style={inputStyle}
                value={mode}
                onChange={(e) => setMode(e.target.value as MerchMode)}
              >
                <option value="boost">Boost Proporcional (Multiplier)</option>
                <option value="slot_quota">Slot Garantido (1 a cada N)</option>
                <option value="pin">Destaque / Pin</option>
                <option value="block">Ocultar / Bloquear</option>
              </select>
            </div>
            <div>
              <label style={labelStyle}>Prioridade</label>
              <input
                type="number"
                style={inputStyle}
                value={priority}
                onChange={(e) => setPriority(Number(e.target.value))}
              />
            </div>
          </div>

          {mode !== 'block' && (
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px' }}>
              <div>
                <label style={labelStyle}>
                  Multiplicador ({multiplier.toFixed(2)}x)
                </label>
                <input
                  type="range"
                  min={0.1}
                  max={2.0}
                  step={0.05}
                  value={multiplier}
                  onChange={(e) => setMultiplier(Number(e.target.value))}
                  style={{ width: '100%' }}
                />
              </div>
              <div>
                <label style={labelStyle}>Bônus Aditivo ({additive.toFixed(2)})</label>
                <input
                  type="range"
                  min={-0.5}
                  max={1.0}
                  step={0.05}
                  value={additive}
                  onChange={(e) => setAdditive(Number(e.target.value))}
                  style={{ width: '100%' }}
                />
              </div>
            </div>
          )}

          {mode === 'slot_quota' && (
            <div>
              <label style={labelStyle}>Frequência do Slot (1 a cada N itens)</label>
              <input
                type="number"
                min={1}
                max={50}
                style={inputStyle}
                value={quotaEveryN}
                onChange={(e) => setQuotaEveryN(Number(e.target.value))}
              />
            </div>
          )}

          <div>
            <label style={labelStyle}>Marcas / Termos no Nome (separados por vírgula)</label>
            <input
              style={inputStyle}
              placeholder="Ex: samsung, galaxy, crystal"
              value={tokensInput}
              onChange={(e) => setTokensInput(e.target.value)}
            />
          </div>

          <div>
            <label style={labelStyle}>Categorias (separadas por vírgula)</label>
            <input
              style={inputStyle}
              placeholder="Ex: tv, climatizacao, eletroportateis"
              value={categoriesInput}
              onChange={(e) => setCategoriesInput(e.target.value)}
            />
          </div>

          <div>
            <label style={labelStyle}>SKUs / RefIDs específicos (separados por vírgula)</label>
            <input
              style={inputStyle}
              placeholder="Ex: 156101, 203941"
              value={skusInput}
              onChange={(e) => setSkusInput(e.target.value)}
            />
          </div>

          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '12px' }}>
            <div>
              <label style={labelStyle}>Preço Mínimo (R$)</label>
              <input
                type="number"
                style={inputStyle}
                placeholder="Opcional"
                value={priceMin}
                onChange={(e) => setPriceMin(e.target.value)}
              />
            </div>
            <div>
              <label style={labelStyle}>Preço Máximo (R$)</label>
              <input
                type="number"
                style={inputStyle}
                placeholder="Opcional"
                value={priceMax}
                onChange={(e) => setPriceMax(e.target.value)}
              />
            </div>
          </div>

          <div>
            <label style={labelStyle}>Motivo da Alteração (Auditoria)</label>
            <input
              style={inputStyle}
              placeholder="Ex: Campanha comercial de dezembro"
              value={changeReason}
              onChange={(e) => setChangeReason(e.target.value)}
            />
          </div>

          <div style={{ display: 'flex', gap: '10px', marginTop: '4px' }}>
            <button
              type="submit"
              disabled={saving}
              style={{
                flex: 1,
                padding: '10px 14px',
                borderRadius: 'var(--radius-sm)',
                border: 'none',
                background: 'var(--primary)',
                color: '#FFFFFF',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              {saving ? 'Salvando...' : 'Criar e Ativar Regra'}
            </button>
            <button
              type="button"
              disabled={simLoading || !name.trim()}
              onClick={() => void handleSimulate(true)}
              style={{
                padding: '10px 14px',
                borderRadius: 'var(--radius-sm)',
                border: '1px solid var(--primary-border)',
                background: 'var(--primary-subtle)',
                color: 'var(--primary-hover)',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              Simular Antes
            </button>
          </div>
        </form>

        {/* Active Rules List */}
        <div
          className="panel"
          style={{ padding: '20px', borderRadius: 'var(--radius-lg)', display: 'flex', flexDirection: 'column', gap: '12px' }}
        >
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
              <Tag size={16} color="var(--primary)" />
              <h3 style={{ fontSize: '14px', fontWeight: 700 }}>
                Regras Cadastradas ({rules.length})
              </h3>
            </div>
          </div>

          {loading ? (
            <div style={{ padding: '32px', textAlign: 'center', color: 'var(--text-tertiary)' }}>
              Carregando regras comerciais...
            </div>
          ) : rules.length === 0 ? (
            <div
              style={{
                padding: '32px',
                textAlign: 'center',
                color: 'var(--text-tertiary)',
                border: '1px dashed var(--border-muted)',
                borderRadius: 'var(--radius-md)',
              }}
            >
              Nenhuma regra comercial cadastrada ainda. Crie a primeira ao lado para impulsionar marcas, linhas ou categorias.
            </div>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: '10px' }}>
              {rules.map((r) => (
                <div
                  key={r.id}
                  style={{
                    padding: '14px',
                    borderRadius: 'var(--radius-md)',
                    border: `1px solid ${r.active ? 'var(--primary-border)' : 'var(--border-subtle)'}`,
                    background: 'var(--bg-surface-elevated)',
                    display: 'flex',
                    flexDirection: 'column',
                    gap: '8px',
                    opacity: r.active ? 1 : 0.65,
                  }}
                >
                  <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', gap: '10px' }}>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexWrap: 'wrap' }}>
                      <span style={{ fontWeight: 700, fontSize: '13px', color: 'var(--text-primary)' }}>
                        {r.name}
                      </span>
                      <span
                        style={{
                          fontSize: '11px',
                          padding: '2px 7px',
                          borderRadius: '999px',
                          background: r.active ? 'var(--success-subtle)' : 'var(--bg-input)',
                          color: r.active ? 'var(--success)' : 'var(--text-tertiary)',
                          border: `1px solid ${r.active ? 'var(--success-border)' : 'var(--border-muted)'}`,
                        }}
                      >
                        {r.active ? 'Ativa' : 'Pausada'}
                      </span>
                      <span
                        className="font-mono"
                        style={{
                          fontSize: '11px',
                          padding: '2px 7px',
                          borderRadius: '999px',
                          background: 'var(--primary-subtle)',
                          color: 'var(--primary-hover)',
                        }}
                      >
                        {r.matched_count} produtos
                      </span>
                    </div>

                    <div style={{ display: 'flex', alignItems: 'center', gap: '6px' }}>
                      <button
                        type="button"
                        title={r.active ? 'Pausar regra' : 'Ativar regra'}
                        onClick={() => void handleToggleActive(r)}
                        style={{
                          padding: '5px 8px',
                          borderRadius: 'var(--radius-xs)',
                          border: '1px solid var(--border-muted)',
                          background: 'var(--bg-input)',
                          color: r.active ? 'var(--warning)' : 'var(--success)',
                          cursor: 'pointer',
                        }}
                      >
                        <Power size={13} />
                      </button>
                      <button
                        type="button"
                        title="Remover regra"
                        onClick={() => void handleDelete(r)}
                        style={{
                          padding: '5px 8px',
                          borderRadius: 'var(--radius-xs)',
                          border: '1px solid var(--danger-border)',
                          background: 'var(--danger-subtle)',
                          color: 'var(--danger)',
                          cursor: 'pointer',
                        }}
                      >
                        <Trash2 size={13} />
                      </button>
                    </div>
                  </div>

                  <div style={{ fontSize: '12px', color: 'var(--text-secondary)', display: 'flex', gap: '12px', flexWrap: 'wrap' }}>
                    <span>
                      <strong>Ação:</strong> {MODE_LABELS[r.action.mode]}
                      {r.action.mode !== 'block' ? ` (${r.action.multiplier.toFixed(2)}x` : ''}
                      {r.action.mode !== 'block' && r.action.additive !== 0 ? `, ${r.action.additive > 0 ? '+' : ''}${r.action.additive.toFixed(2)}` : ''}
                      {r.action.mode !== 'block' ? ')' : ''}
                      {r.action.mode === 'slot_quota' && r.action.quota_every_n ? ` · 1/${r.action.quota_every_n}` : ''}
                    </span>
                    {r.target.tokens && r.target.tokens.length > 0 && (
                      <span><strong>Termos:</strong> {r.target.tokens.join(', ')}</span>
                    )}
                    {r.target.categories && r.target.categories.length > 0 && (
                      <span><strong>Categorias:</strong> {r.target.categories.join(', ')}</span>
                    )}
                    {r.target.product_ids && r.target.product_ids.length > 0 && (
                      <span><strong>SKUs:</strong> {r.target.product_ids.length} itens</span>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Side-by-Side Feed Simulator */}
      <div
        className="panel"
        style={{ padding: '20px', borderRadius: 'var(--radius-lg)', display: 'flex', flexDirection: 'column', gap: '16px' }}
      >
        <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', flexWrap: 'wrap', gap: '12px' }}>
          <div>
            <h3 style={{ fontSize: '14px', fontWeight: 700 }}>
              Simulador Fiel de Feed (Baseline vs. Com Regras)
            </h3>
            <p style={{ fontSize: '12px', color: 'var(--text-secondary)' }}>
              Veja lado a lado como as regras comerciais alteram a ordenação real para um cliente específico.
            </p>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '10px' }}>
            <input
              style={{ ...inputStyle, width: '190px' }}
              placeholder="ID_CLIENTE (vazio = cold-start)"
              value={simClientId}
              onChange={(e) => setSimClientId(e.target.value)}
            />
            <input
              type="number"
              min={3}
              max={30}
              style={{ ...inputStyle, width: '75px' }}
              value={simK}
              onChange={(e) => setSimK(Number(e.target.value))}
            />
            <button
              type="button"
              disabled={simLoading}
              onClick={() => void handleSimulate(false)}
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: '6px',
                padding: '8px 14px',
                borderRadius: 'var(--radius-sm)',
                border: 'none',
                background: 'var(--primary)',
                color: '#FFFFFF',
                fontWeight: 600,
                cursor: 'pointer',
              }}
            >
              <Play size={14} />
              {simLoading ? 'Simulando...' : 'Simular Ativas'}
            </button>
          </div>
        </div>

        {simError && (
          <div style={{ color: 'var(--danger)', fontSize: '12px' }}>{simError}</div>
        )}

        {simResult && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: '12px' }}>
            {typeof simResult.matched_count === 'number' && (
              <div style={{ fontSize: '12px', color: 'var(--text-secondary)', background: 'var(--bg-surface-elevated)', padding: '8px 12px', borderRadius: 'var(--radius-sm)' }}>
                Regra testada no catálogo completo (motor v2 com estoque VTEX):{' '}
                <strong style={{ color: simResult.matched_count > 0 ? 'var(--primary)' : 'var(--danger)' }}>
                  {simResult.matched_count} produto(s)
                </strong>{' '}
                casaram com os critérios informados.
              </div>
            )}
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: '16px' }}>
            {/* Baseline column */}
            <div style={{ border: '1px solid var(--border-subtle)', borderRadius: 'var(--radius-md)', padding: '12px' }}>
              <div style={{ fontSize: '12px', fontWeight: 700, color: 'var(--text-secondary)', marginBottom: '10px' }}>
                FEED PADRÃO (SEM REGRAS)
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                {simResult.baseline.map((item) => (
                  <div
                    key={item.product_id}
                    style={{
                      padding: '8px 10px',
                      borderRadius: 'var(--radius-xs)',
                      background: 'var(--bg-surface-elevated)',
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      gap: '8px',
                    }}
                  >
                    <span style={{ fontSize: '12px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      <strong className="font-mono" style={{ color: 'var(--text-tertiary)', marginRight: '8px' }}>
                        #{item.rank}
                      </strong>
                      {item.name}
                    </span>
                    <span className="font-mono" style={{ fontSize: '11px', color: 'var(--text-tertiary)' }}>
                      {item.score.toFixed(3)}
                    </span>
                  </div>
                ))}
              </div>
            </div>

            {/* With rules column */}
            <div style={{ border: '1px solid var(--primary-border)', borderRadius: 'var(--radius-md)', padding: '12px' }}>
              <div style={{ fontSize: '12px', fontWeight: 700, color: 'var(--primary-hover)', marginBottom: '10px' }}>
                FEED COM REGRAS COMERCIAIS
              </div>
              <div style={{ display: 'flex', flexDirection: 'column', gap: '6px' }}>
                {simResult.with_rule.map((item) => (
                  <div
                    key={item.product_id}
                    style={{
                      padding: '8px 10px',
                      borderRadius: 'var(--radius-xs)',
                      background: item.multiplier !== 1 || item.additive !== 0
                        ? 'var(--primary-subtle)'
                        : 'var(--bg-surface-elevated)',
                      display: 'flex',
                      justifyContent: 'space-between',
                      alignItems: 'center',
                      gap: '8px',
                    }}
                  >
                    <span style={{ fontSize: '12px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      <strong className="font-mono" style={{ color: 'var(--primary-hover)', marginRight: '8px' }}>
                        #{item.rank_with_rule}
                      </strong>
                      {item.name}
                    </span>
                    <div style={{ display: 'flex', alignItems: 'center', gap: '8px', flexShrink: 0 }}>
                      {item.rank_delta > 0 && (
                        <span style={{ color: 'var(--success)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                          <ArrowUpRight size={13} />+{item.rank_delta}
                        </span>
                      )}
                      {item.rank_delta < 0 && (
                        <span style={{ color: 'var(--danger)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                          <ArrowDownRight size={13} />{item.rank_delta}
                        </span>
                      )}
                      {item.rank_delta === 0 && (
                        <span style={{ color: 'var(--text-tertiary)', fontSize: '11px', display: 'flex', alignItems: 'center' }}>
                          <Minus size={11} />
                        </span>
                      )}
                      <span className="font-mono" style={{ fontSize: '11px', color: 'var(--text-secondary)' }}>
                        {item.score_with_rule.toFixed(3)}
                        {item.multiplier !== 1 ? ` (${item.multiplier.toFixed(2)}x)` : ''}
                      </span>
                    </div>
                  </div>
                ))}
              </div>
            </div>
          </div>
          </div>
        )}
      </div>
    </div>
  );
};
