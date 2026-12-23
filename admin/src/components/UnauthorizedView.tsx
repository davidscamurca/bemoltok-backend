import React from 'react';
import { useAuth } from '../context/useAuth';
import { ShieldAlert, LogOut, RefreshCw, Key } from 'lucide-react';

export const UnauthorizedView: React.FC = () => {
  const { user, signOutUser, refreshAdminStatus, isCheckingAdmin, enableDevMode } = useAuth();

  return (
    <div style={{
      minHeight: '100vh',
      display: 'flex',
      alignItems: 'center',
      justifyContent: 'center',
      padding: '24px',
      background: 'var(--bg-canvas)'
    }}>
      <div className="glass-panel" style={{
        maxWidth: '480px',
        width: '100%',
        padding: '32px 28px',
        textAlign: 'center',
        boxShadow: '0 20px 40px rgba(0, 0, 0, 0.5)'
      }}>
        {/* Warning Icon */}
        <div style={{
          width: '52px',
          height: '52px',
          margin: '0 auto 16px',
          borderRadius: 'var(--radius-md)',
          background: 'var(--danger-bg)',
          border: '1px solid var(--danger-border)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center'
        }}>
          <ShieldAlert size={26} color="var(--danger-text)" />
        </div>

        <h1 style={{ fontSize: '18px', fontWeight: 700, letterSpacing: '-0.3px', margin: '0 0 8px 0' }}>
          Acesso Restrito ao Painel
        </h1>
        <p style={{ color: 'var(--text-muted)', fontSize: '13px', lineHeight: '1.5', margin: '0 0 20px 0' }}>
          Sua conta foi autenticada com sucesso, porém não possui permissão de administrador no backend BemolTok.
        </p>

        {/* User Card */}
        <div style={{
          background: 'var(--bg-canvas)',
          border: '1px solid var(--border-subtle)',
          borderRadius: 'var(--radius-sm)',
          padding: '14px 16px',
          marginBottom: '20px',
          textAlign: 'left'
        }}>
          <div style={{ fontSize: '11px', color: 'var(--text-dim)', textTransform: 'uppercase', letterSpacing: '0.5px', marginBottom: '8px', fontWeight: 600 }}>
            Identidade Detectada
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: '12px', marginBottom: '8px' }}>
            {user?.photoURL ? (
              <img
                src={user.photoURL}
                alt="Avatar"
                style={{ width: '32px', height: '32px', borderRadius: '50%' }}
              />
            ) : (
              <div style={{
                width: '32px',
                height: '32px',
                borderRadius: '50%',
                background: 'var(--bg-elevated)',
                border: '1px solid var(--border-medium)',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                fontWeight: 600,
                fontSize: '12px',
                color: 'var(--primary)'
              }}>
                {user?.email?.charAt(0).toUpperCase() || 'U'}
              </div>
            )}
            <div>
              <div style={{ fontSize: '13px', fontWeight: 600, color: 'var(--text-main)' }}>
                {user?.displayName || user?.email || 'Usuário'}
              </div>
              <div style={{ fontSize: '12px', color: 'var(--text-muted)' }}>
                {user?.email}
              </div>
            </div>
          </div>
          <div style={{ fontSize: '11px', color: 'var(--text-dim)', wordBreak: 'break-all', fontFamily: 'var(--font-mono)' }}>
            UID: {user?.uid || 'N/A'}
          </div>
        </div>

        {/* Instructions */}
        <div style={{
          background: 'rgba(245, 158, 11, 0.05)',
          border: '1px solid rgba(245, 158, 11, 0.2)',
          borderRadius: 'var(--radius-sm)',
          padding: '12px 14px',
          marginBottom: '20px',
          fontSize: '12px',
          color: '#FBBF24',
          textAlign: 'left',
          lineHeight: '1.5'
        }}>
          <strong>Instruções de provisionamento:</strong>
          <ul style={{ paddingLeft: '18px', marginTop: '6px', marginBottom: 0, color: 'var(--text-muted)' }}>
            <li>Adicionar o UID ou e-mail na coleção <code>admin_users</code> do Firestore; OU</li>
            <li>Adicionar o e-mail na variável <code>ADMIN_EMAILS</code> no servidor Go.</li>
          </ul>
        </div>

        {/* Action Buttons */}
        <div style={{ display: 'flex', gap: '8px', justifyContent: 'center', marginBottom: '14px' }}>
          <button
            onClick={() => refreshAdminStatus()}
            disabled={isCheckingAdmin}
            className="btn btn-primary"
            style={{ flex: 1, justifyContent: 'center' }}
          >
            <RefreshCw size={14} className={isCheckingAdmin ? 'spinning' : ''} />
            {isCheckingAdmin ? 'Verificando...' : 'Revalidar Acesso'}
          </button>
          <button
            onClick={() => signOutUser()}
            className="btn btn-secondary"
            style={{ flex: 1, justifyContent: 'center' }}
          >
            <LogOut size={14} />
            Trocar de Conta
          </button>
        </div>

        {/* Local Dev Override Button */}
        <div style={{ paddingTop: '12px', borderTop: '1px solid var(--border-subtle)' }}>
          <button
            onClick={() => enableDevMode()}
            className="btn"
            style={{
              background: 'transparent',
              color: 'var(--text-dim)',
              fontSize: '11px',
              padding: '4px 8px',
              margin: '0 auto',
              cursor: 'pointer'
            }}
          >
            <Key size={12} />
            Continuar em modo desenvolvedor local
          </button>
        </div>
      </div>
    </div>
  );
};
