import React, { useState, useEffect } from 'react';
import { useAuth } from '../context/useAuth';
import { api, API_BASE_URL } from '../services/api';
import { Shield, Sparkles, Activity, AlertCircle, Key, Mail, ArrowLeft } from 'lucide-react';

export const LoginView: React.FC = () => {
  const { signInWithGoogle, requestOtp, verifyOtp, authError, enableDevMode } = useAuth();
  const [email, setEmail] = useState('');
  const [otpCode, setOtpCode] = useState('');
  const [otpSent, setOtpSent] = useState(false);
  const [loading, setLoading] = useState(false);
  const [devTokenInput, setDevTokenInput] = useState('');
  const [backendHealth, setBackendHealth] = useState<{ ok: boolean; latencyMs: number } | null>(null);

  useEffect(() => {
    let mounted = true;
    api.checkHealth().then((res) => {
      if (mounted) setBackendHealth(res);
    });
    return () => { mounted = false; };
  }, []);

  const handleGoogleLogin = async () => {
    setLoading(true);
    try {
      await signInWithGoogle();
    } catch {
      // Error handled by AuthContext
    } finally {
      setLoading(false);
    }
  };

  const handleRequestOtp = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!email.trim()) return;
    setLoading(true);
    try {
      await requestOtp(email);
      setOtpSent(true);
    } catch {
      // Error handled by AuthContext
    } finally {
      setLoading(false);
    }
  };

  const handleVerifyOtp = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!email.trim() || !otpCode.trim()) return;
    setLoading(true);
    try {
      await verifyOtp(email, otpCode);
    } catch {
      // Error handled by AuthContext
    } finally {
      setLoading(false);
    }
  };

  const handleDevBypass = () => {
    enableDevMode(devTokenInput.trim() || 'bemoltok-local-admin');
  };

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
        maxWidth: '440px',
        width: '100%',
        padding: '32px 28px',
        boxShadow: 'var(--shadow-lg)'
      }}>
        {/* Header with Logo */}
        <div style={{ textAlign: 'center', marginBottom: '24px' }}>
          <div style={{
            width: '48px',
            height: '48px',
            margin: '0 auto 14px',
            borderRadius: 'var(--radius-md)',
            background: 'var(--bg-elevated)',
            border: '1px solid var(--border-medium)',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            color: 'var(--primary)'
          }}>
            <Shield size={24} />
          </div>
          <h1 style={{ fontSize: '20px', fontWeight: 700, letterSpacing: '-0.3px', margin: '0 0 6px 0' }}>
            BemolTok <span style={{ color: 'var(--primary)' }}>Admin</span>
          </h1>
          <p style={{ color: 'var(--text-muted)', fontSize: '13px', margin: 0 }}>
            Painel Operacional de Recomendação & Pesos
          </p>
        </div>

        {/* Backend Status Pill */}
        <div style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          background: 'var(--bg-canvas)',
          border: '1px solid var(--border-subtle)',
          borderRadius: 'var(--radius-sm)',
          padding: '8px 12px',
          marginBottom: '20px',
          fontSize: '12px'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px' }}>
            <Activity size={13} color={backendHealth?.ok ? 'var(--success-text)' : '#F59E0B'} />
            <span style={{ color: 'var(--text-muted)' }}>BFF Go ({API_BASE_URL}):</span>
          </div>
          {backendHealth === null ? (
            <span style={{ color: 'var(--text-dim)' }}>Conectando...</span>
          ) : backendHealth.ok ? (
            <span style={{ color: 'var(--success-text)', fontWeight: 600, fontFamily: 'var(--font-mono)' }}>
              Online ({backendHealth.latencyMs}ms)
            </span>
          ) : (
            <span style={{ color: 'var(--danger-text)', fontWeight: 600 }}>Offline / Verificando</span>
          )}
        </div>

        {/* Error Alert */}
        {authError && (
          <div style={{
            background: 'var(--danger-bg)',
            border: '1px solid var(--danger-border)',
            borderRadius: 'var(--radius-sm)',
            padding: '10px 12px',
            marginBottom: '16px',
            display: 'flex',
            alignItems: 'flex-start',
            gap: '8px'
          }}>
            <AlertCircle size={16} color="var(--danger-text)" style={{ flexShrink: 0, marginTop: '2px' }} />
            <div style={{ fontSize: '12px', color: 'var(--danger-text)', lineHeight: '1.4' }}>
              {authError}
            </div>
          </div>
        )}

        {/* Main Action: Corporate Email OTP (same flow as BemolTok App) */}
        {!otpSent ? (
          <form onSubmit={handleRequestOtp} style={{ display: 'flex', flexDirection: 'column', gap: '10px', marginBottom: '14px' }}>
            <label style={{ fontSize: '12px', fontWeight: 600, color: 'var(--text-main)', display: 'flex', alignItems: 'center', gap: '6px' }}>
              <Mail size={14} color="var(--primary)" />
              E-mail Corporativo (@bemol.com.br)
            </label>
            <input
              type="email"
              placeholder="colaborador@bemol.com.br"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              className="input-field"
              required
            />
            <button type="submit" disabled={loading || !email.trim()} className="btn btn-primary" style={{ width: '100%', justifyContent: 'center', padding: '10px 16px' }}>
              {loading ? 'Enviando código...' : 'Enviar Código de Acesso (OTP)'}
            </button>
          </form>
        ) : (
          <form onSubmit={handleVerifyOtp} style={{ display: 'flex', flexDirection: 'column', gap: '10px', marginBottom: '14px' }}>
            <div style={{ fontSize: '12px', color: 'var(--text-muted)', lineHeight: '1.4' }}>
              Enviamos um código de 6 dígitos para <strong style={{ color: 'var(--text-main)' }}>{email}</strong>.
            </div>
            <input
              type="text"
              inputMode="numeric"
              maxLength={6}
              placeholder="000000"
              value={otpCode}
              onChange={(e) => setOtpCode(e.target.value)}
              className="input-field font-mono"
              style={{ fontSize: '18px', letterSpacing: '6px', textAlign: 'center' }}
              required
            />
            <button type="submit" disabled={loading || otpCode.trim().length < 6} className="btn btn-primary" style={{ width: '100%', justifyContent: 'center', padding: '10px 16px' }}>
              {loading ? 'Validando...' : 'Validar e Entrar'}
            </button>
            <button
              type="button"
              disabled={loading}
              onClick={() => { setOtpSent(false); setOtpCode(''); }}
              className="btn btn-secondary"
              style={{ width: '100%', justifyContent: 'center', fontSize: '12px' }}
            >
              <ArrowLeft size={13} />
              Usar outro e-mail
            </button>
          </form>
        )}

        {/* Divider */}
        <div style={{
          display: 'flex',
          alignItems: 'center',
          gap: '12px',
          margin: '14px 0',
          color: 'var(--text-dim)',
          fontSize: '11px',
          textTransform: 'uppercase',
          letterSpacing: '0.5px'
        }}>
          <div style={{ flex: 1, height: '1px', background: 'var(--border-subtle)' }} />
          <span>ou</span>
          <div style={{ flex: 1, height: '1px', background: 'var(--border-subtle)' }} />
        </div>

        {/* Optional Google Workspace Sign-In */}
        <button
          onClick={handleGoogleLogin}
          disabled={loading}
          className="btn btn-secondary"
          style={{
            width: '100%',
            padding: '9px 14px',
            fontSize: '12px',
            fontWeight: 600,
            marginBottom: '6px',
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'center',
            gap: '8px'
          }}
        >
          <svg width="15" height="15" viewBox="0 0 24 24">
            <path fill="#4285F4" d="M23.745 12.27c0-.7-.06-1.4-.19-2.07H12v4.51h6.6c-.29 1.52-1.14 2.8-2.4 3.66v3.05h3.88c2.27-2.09 3.665-5.17 3.665-9.15z"/>
            <path fill="#34A853" d="M12 24c3.24 0 5.95-1.08 7.93-2.91l-3.88-3.05c-1.08.72-2.45 1.16-4.05 1.16-3.12 0-5.77-2.1-6.72-4.93H1.24v3.15C3.26 21.36 7.36 24 12 24z"/>
            <path fill="#FBBC05" d="M5.28 14.27c-.25-.72-.38-1.49-.38-2.27s.13-1.55.38-2.27V6.58H1.24C.45 8.16 0 9.97 0 12s.45 3.84 1.24 5.42l4.04-3.15z"/>
            <path fill="#EA4335" d="M12 4.75c1.77 0 3.35.61 4.6 1.8l3.42-3.42C17.95 1.19 15.24 0 12 0 7.36 0 3.26 2.64 1.24 6.58l4.04 3.15c.95-2.83 3.6-4.98 6.72-4.98z"/>
          </svg>
          Entrar com Google (se aplicável)
        </button>

        {/* Local Dev Access Panel — only visible in local Vite dev mode */}
        {import.meta.env.DEV && (
          <div style={{
            marginTop: '16px',
            padding: '12px 14px',
            borderRadius: 'var(--radius-sm)',
            background: 'var(--bg-canvas)',
            border: '1px dashed var(--border-medium)'
          }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '6px', marginBottom: '6px' }}>
              <Key size={14} color="var(--primary)" />
              <span style={{ fontSize: '11px', fontWeight: 600, color: 'var(--text-main)', textTransform: 'uppercase', letterSpacing: '0.4px' }}>
                Modo Desenvolvedor / Localhost
              </span>
            </div>
            <p style={{ fontSize: '12px', color: 'var(--text-muted)', marginBottom: '8px', lineHeight: '1.4' }}>
              Acesso administrativo local sem necessidade de autenticação Google.
            </p>
            <div style={{ display: 'flex', gap: '8px' }}>
              <input
                type="text"
                placeholder="Token de teste (opcional)"
                value={devTokenInput}
                onChange={(e) => setDevTokenInput(e.target.value)}
                className="input-field"
                style={{ fontSize: '12px', padding: '5px 8px' }}
              />
              <button
                onClick={handleDevBypass}
                type="button"
                className="btn btn-secondary"
                style={{ fontSize: '12px', padding: '5px 12px', whiteSpace: 'nowrap' }}
              >
                <Sparkles size={13} color="var(--primary)" />
                Bypass Dev
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
};
