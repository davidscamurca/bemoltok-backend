import React, { useState } from 'react';
import type { DiffEntry } from '../types';
import { X, AlertTriangle, ArrowRight, Rocket } from 'lucide-react';

interface DiffModalProps {
  isOpen: boolean;
  onClose: () => void;
  onConfirm: (changeReason: string) => Promise<void>;
  title: string;
  subtitle?: string;
  diffs: DiffEntry[];
  confirmButtonText?: string;
  isActionDangerous?: boolean;
}

export const DiffModal: React.FC<DiffModalProps> = ({
  isOpen,
  onClose,
  onConfirm,
  title,
  subtitle,
  diffs,
  confirmButtonText = 'Confirmar & Aplicar',
  isActionDangerous = false,
}) => {
  const [changeReason, setChangeReason] = useState('');
  const [loading, setLoading] = useState(false);
  const [validationError, setValidationError] = useState<string | null>(null);

  if (!isOpen) return null;

  const handleConfirm = async () => {
    if (!changeReason.trim() || changeReason.trim().length < 5) {
      setValidationError('O motivo da alteração é obrigatório para conformidade de auditoria (mínimo de 5 caracteres).');
      return;
    }
    setValidationError(null);
    setLoading(true);
    try {
      await onConfirm(changeReason.trim());
      onClose();
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Falha na confirmação';
      setValidationError(msg);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div style={{
      position: 'fixed',
      inset: 0,
      background: 'rgba(0, 0, 0, 0.7)',
      backdropFilter: 'blur(3px)',
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'center',
      zIndex: 100,
      padding: '20px'
    }}>
      <div className="panel-elevated" style={{
        maxWidth: '640px',
        width: '100%',
        maxHeight: '85vh',
        display: 'flex',
        flexDirection: 'column',
        boxShadow: 'var(--shadow-lg)'
      }}>
        {/* Header */}
        <div style={{
          padding: '16px 20px',
          borderBottom: '1px solid var(--border-subtle)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between'
        }}>
          <div>
            <h3 style={{ fontSize: '15px', fontWeight: 600, color: 'var(--text-primary)' }}>
              {title}
            </h3>
            {subtitle && (
              <p style={{ fontSize: '12px', color: 'var(--text-secondary)', marginTop: '2px' }}>
                {subtitle}
              </p>
            )}
          </div>
          <button
            onClick={onClose}
            disabled={loading}
            style={{
              background: 'none',
              border: 'none',
              color: 'var(--text-tertiary)',
              cursor: 'pointer',
              padding: '4px',
              borderRadius: 'var(--radius-xs)',
              display: 'flex',
              alignItems: 'center'
            }}
          >
            <X size={18} />
          </button>
        </div>

        {/* Content Body */}
        <div style={{ padding: '20px', overflowY: 'auto', flex: 1 }}>
          <div style={{ marginBottom: '12px', display: 'flex', alignItems: 'center', justifyContent: 'space-between' }}>
            <span style={{ fontSize: '11px', fontWeight: 700, color: 'var(--text-tertiary)', textTransform: 'uppercase', letterSpacing: '0.5px' }}>
              Parâmetros Alterados ({diffs.length})
            </span>
          </div>

          {diffs.length > 0 ? (
            <div style={{
              borderRadius: 'var(--radius-sm)',
              border: '1px solid var(--border-subtle)',
              overflow: 'hidden',
              background: 'var(--bg-canvas)'
            }}>
              <table className="admin-table">
                <thead>
                  <tr>
                    <th>Parâmetro</th>
                    <th>Valor Anterior</th>
                    <th style={{ width: '24px' }}></th>
                    <th>Novo Valor</th>
                  </tr>
                </thead>
                <tbody>
                  {diffs.map((d) => (
                    <tr key={d.key}>
                      <td>
                        <div style={{ fontWeight: 600, color: 'var(--text-primary)' }}>{d.label}</div>
                        <div style={{ fontSize: '11px', color: 'var(--text-tertiary)', fontFamily: 'JetBrains Mono' }}>{d.key}</div>
                      </td>
                      <td style={{ fontFamily: 'JetBrains Mono', color: 'var(--text-secondary)' }}>
                        {d.before}{d.unit ? ` ${d.unit}` : ''}
                      </td>
                      <td style={{ color: 'var(--primary)', textAlign: 'center' }}>
                        <ArrowRight size={13} />
                      </td>
                      <td style={{ fontFamily: 'JetBrains Mono', fontWeight: 600, color: '#38BDF8' }}>
                        {d.after}{d.unit ? ` ${d.unit}` : ''}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <div style={{
              padding: '20px',
              textAlign: 'center',
              color: 'var(--text-secondary)',
              border: '1px dashed var(--border-subtle)',
              borderRadius: 'var(--radius-sm)'
            }}>
              Nenhuma alteração detectada.
            </div>
          )}

          {/* Change Reason Input */}
          <div style={{ marginTop: '20px' }}>
            <label style={{ fontSize: '12px', fontWeight: 600, display: 'block', marginBottom: '6px' }}>
              Motivo da Alteração <span style={{ color: 'var(--danger)' }}>*</span>
            </label>
            <textarea
              rows={3}
              placeholder="Ex: Aumentando exploração (UCB C = 1.2) para impulsionar novos criadores durante a campanha."
              value={changeReason}
              onChange={(e) => setChangeReason(e.target.value)}
              className="input-field"
              style={{ resize: 'vertical', minHeight: '68px', fontSize: '13px' }}
              required
            />
            <span style={{ fontSize: '11px', color: 'var(--text-tertiary)', marginTop: '4px', display: 'block' }}>
              Esta justificativa é registrada na trilha imutável de auditoria no Firestore.
            </span>
          </div>

          {validationError && (
            <div style={{
              marginTop: '14px',
              padding: '9px 12px',
              borderRadius: 'var(--radius-sm)',
              background: 'var(--danger-subtle)',
              border: '1px solid var(--danger-border)',
              color: '#F87171',
              fontSize: '12px',
              display: 'flex',
              alignItems: 'center',
              gap: '8px'
            }}>
              <AlertTriangle size={15} style={{ flexShrink: 0 }} />
              <span>{validationError}</span>
            </div>
          )}
        </div>

        {/* Footer */}
        <div style={{
          padding: '12px 20px',
          borderTop: '1px solid var(--border-subtle)',
          display: 'flex',
          justifyContent: 'flex-end',
          gap: '8px',
          background: 'var(--bg-surface)'
        }}>
          <button
            onClick={onClose}
            disabled={loading}
            className="btn btn-secondary"
          >
            Cancelar
          </button>
          <button
            onClick={handleConfirm}
            disabled={loading || diffs.length === 0}
            className={`btn ${isActionDangerous ? 'btn-danger' : 'btn-primary'}`}
          >
            <Rocket size={14} />
            {loading ? 'Aplicando...' : confirmButtonText}
          </button>
        </div>
      </div>
    </div>
  );
};
