import React, { useState, useEffect } from 'react';
import { useAuth } from '../context/useAuth';
import { api } from '../services/api';
import { 
  Home,
  Sliders, 
  History, 
  Activity, 
  LogOut, 
  Sparkles,
  ChevronRight,
  Megaphone,
  Sun,
  Moon
} from 'lucide-react';

export type ActiveTab = 'overview' | 'recommender' | 'merchandising' | 'audit' | 'diagnostics';

interface LayoutProps {
  activeTab: ActiveTab;
  setActiveTab: (tab: ActiveTab) => void;
  children: React.ReactNode;
}

export const Layout: React.FC<LayoutProps> = ({ activeTab, setActiveTab, children }) => {
  const { user, signOutUser, devModeActive, disableDevMode } = useAuth();
  const [backendHealth, setBackendHealth] = useState<{ ok: boolean; latencyMs: number } | null>(null);
  const [theme, setTheme] = useState<'light' | 'dark'>(() => {
    const saved = localStorage.getItem('bemoltok_admin_theme');
    return saved === 'dark' ? 'dark' : 'light';
  });

  useEffect(() => {
    document.documentElement.setAttribute('data-theme', theme);
    localStorage.setItem('bemoltok_admin_theme', theme);
  }, [theme]);

  useEffect(() => {
    let mounted = true;
    const check = () => {
      api.checkHealth().then((res) => {
        if (mounted) setBackendHealth(res);
      });
    };
    check();
    const interval = setInterval(check, 15000);
    return () => {
      mounted = false;
      clearInterval(interval);
    };
  }, []);

  const navItems = [
    {
      id: 'overview' as ActiveTab,
      label: 'Visão Geral',
      description: 'Status do ecossistema, versões ativas e saúde do BFF',
      icon: Home,
    },
    {
      id: 'recommender' as ActiveTab,
      label: 'Recomendação',
      description: 'Personalização, exploração UCB e cadência do feed online',
      icon: Sliders,
    },
    {
      id: 'merchandising' as ActiveTab,
      label: 'Campanhas',
      description: 'Priorização de marcas, linhas, categorias, SKUs e simulador de feed',
      icon: Megaphone,
    },
    {
      id: 'audit' as ActiveTab,
      label: 'Histórico',
      description: 'Trilha de auditoria e rollback operacional em 1 clique',
      icon: History,
    },
    {
      id: 'diagnostics' as ActiveTab,
      label: 'Sistema',
      description: 'Telemetria do BFF Go, endpoints e cache de memória',
      icon: Activity,
    },
  ];

  const currentNav = navItems.find((item) => item.id === activeTab) || navItems[0];

  return (
    <div style={{ display: 'flex', minHeight: '100vh', background: 'var(--bg-canvas)' }}>
      {/* Sidebar */}
      <aside style={{
        width: '240px',
        borderRight: '1px solid var(--border-subtle)',
        background: 'var(--bg-sidebar)',
        display: 'flex',
        flexDirection: 'column',
        position: 'sticky',
        top: 0,
        height: '100vh',
        zIndex: 20
      }}>
        {/* Brand Header */}
        <div style={{
          padding: '16px 18px',
          borderBottom: '1px solid var(--border-subtle)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '9px' }}>
            <div style={{
              width: '26px',
              height: '26px',
              borderRadius: 'var(--radius-xs)',
              background: '#0284C7',
              display: 'flex',
              alignItems: 'center',
              justifyContent: 'center',
              fontWeight: 800,
              fontSize: '13px',
              color: '#FFFFFF'
            }}>
              B
            </div>
            <div>
              <span style={{ fontSize: '13px', fontWeight: 700, color: 'var(--text-primary)' }}>
                BemolTok
              </span>
              <span style={{ fontSize: '11px', color: 'var(--text-tertiary)', marginLeft: '4px' }}>
                Admin
              </span>
            </div>
          </div>
          <span className="badge badge-neutral" style={{ fontSize: '9px', padding: '1px 5px' }}>
            CONSOLE
          </span>
        </div>

        {/* Navigation Items */}
        <nav style={{ padding: '14px 10px', flex: 1, display: 'flex', flexDirection: 'column', gap: '3px' }}>
          <div style={{
            fontSize: '10px',
            fontWeight: 700,
            textTransform: 'uppercase',
            letterSpacing: '0.6px',
            color: 'var(--text-tertiary)',
            padding: '6px 10px 4px'
          }}>
            Controle & Operação
          </div>
          {navItems.map((item) => {
            const Icon = item.icon;
            const isActive = activeTab === item.id;
            return (
              <button
                key={item.id}
                onClick={() => setActiveTab(item.id)}
                style={{
                  display: 'flex',
                  alignItems: 'center',
                  gap: '10px',
                  width: '100%',
                  padding: '9px 11px',
                  borderRadius: 'var(--radius-sm)',
                  background: isActive ? 'var(--primary-subtle)' : 'transparent',
                  border: isActive ? '1px solid var(--primary-border)' : '1px solid transparent',
                  color: isActive ? 'var(--primary-hover)' : 'var(--text-secondary)',
                  cursor: 'pointer',
                  textAlign: 'left',
                  fontSize: '13px',
                  fontWeight: isActive ? 600 : 500,
                  transition: 'background-color 0.15s ease, color 0.15s ease'
                }}
              >
                <Icon size={16} color={isActive ? 'var(--primary-hover)' : 'currentColor'} />
                <span style={{ flex: 1 }}>{item.label}</span>
                {isActive && <ChevronRight size={13} color="var(--primary-hover)" />}
              </button>
            );
          })}
        </nav>

        {/* Dev Mode Banner (if active) */}
        {devModeActive && (
          <div style={{
            margin: '0 10px 10px',
            padding: '8px 10px',
            background: 'var(--warning-subtle)',
            border: '1px solid var(--warning-border)',
            borderRadius: 'var(--radius-sm)',
            fontSize: '11px',
            color: '#FCD34D'
          }}>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '2px' }}>
              <span style={{ fontWeight: 600, display: 'flex', alignItems: 'center', gap: '4px' }}>
                <Sparkles size={11} /> Dev Bypass
              </span>
              <button
                onClick={disableDevMode}
                style={{
                  background: 'none',
                  border: 'none',
                  color: '#FDE68A',
                  cursor: 'pointer',
                  fontSize: '10px',
                  textDecoration: 'underline'
                }}
              >
                Sair
              </button>
            </div>
            <span style={{ color: 'var(--text-secondary)' }}>Usando token mock</span>
          </div>
        )}

        {/* User Card in Footer */}
        <div style={{
          padding: '12px 14px',
          borderTop: '1px solid var(--border-subtle)',
          background: 'var(--bg-canvas)'
        }}>
          <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: '8px' }}>
            <div style={{ display: 'flex', alignItems: 'center', gap: '8px', minWidth: 0 }}>
              <div style={{
                width: '24px',
                height: '24px',
                borderRadius: '50%',
                background: 'var(--border-muted)',
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'center',
                fontWeight: 600,
                fontSize: '11px',
                color: 'var(--text-primary)'
              }}>
                {user?.email?.charAt(0).toUpperCase() || (devModeActive ? 'D' : 'A')}
              </div>
              <div style={{ minWidth: 0 }}>
                <div style={{
                  fontSize: '12px',
                  fontWeight: 600,
                  color: 'var(--text-primary)',
                  whiteSpace: 'nowrap',
                  overflow: 'hidden',
                  textOverflow: 'ellipsis'
                }}>
                  {user?.displayName || (devModeActive ? 'Dev Admin' : user?.email?.split('@')[0]) || 'Admin'}
                </div>
              </div>
            </div>
            <span className="badge badge-active" style={{ fontSize: '9px', padding: '1px 5px' }}>
              ADMIN
            </span>
          </div>

          <button
            onClick={() => signOutUser()}
            className="btn btn-secondary btn-sm"
            style={{ width: '100%', justifyContent: 'center' }}
          >
            <LogOut size={12} />
            Desconectar
          </button>
        </div>
      </aside>

      {/* Main Content Area */}
      <div style={{ flex: 1, display: 'flex', flexDirection: 'column', minWidth: 0 }}>
        {/* Top Header Bar */}
        <header style={{
          height: '52px',
          borderBottom: '1px solid var(--border-subtle)',
          background: 'var(--bg-surface)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '0 24px',
          position: 'sticky',
          top: 0,
          zIndex: 10
        }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: '8px', minWidth: 0 }}>
            <span style={{ fontSize: '13px', fontWeight: 600, color: 'var(--text-primary)' }}>
              {currentNav.label}
            </span>
            <span style={{ color: 'var(--border-muted)' }}>/</span>
            <span style={{ fontSize: '12px', color: 'var(--text-tertiary)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
              {currentNav.description}
            </span>
          </div>

          <div style={{ display: 'flex', gap: '8px', alignItems: 'center' }}>
            <button
              type="button"
              onClick={() => setTheme(theme === 'light' ? 'dark' : 'light')}
              className="btn btn-secondary btn-sm"
              title={theme === 'light' ? 'Mudar para tema escuro' : 'Mudar para tema claro'}
              style={{ flexShrink: 0 }}
            >
              {theme === 'light' ? <Moon size={13} /> : <Sun size={13} />}
              {theme === 'light' ? 'Escuro' : 'Claro'}
            </button>
            <span style={{ color: backendHealth?.ok ? 'var(--success-text)' : 'var(--danger-text)', fontWeight: 600 }}>
              <div style={{
                display: 'inline-flex',
                alignItems: 'center',
                gap: '7px',
                padding: '4px 10px',
                borderRadius: 'var(--radius-sm)',
                background: 'var(--bg-surface-elevated)',
                border: '1px solid var(--border-subtle)',
                fontSize: '11px',
                fontFamily: 'var(--font-mono)',
                flexShrink: 0
              }}>
                <div
                  className="live-indicator"
                  style={{
                    backgroundColor: backendHealth?.ok ? 'var(--success)' : 'var(--danger)'
                  }}
                />
                <span>
                  {backendHealth?.ok ? `BFF Go (${backendHealth.latencyMs}ms)` : 'BFF Inacessível'}
                </span>
              </div>
            </span>
          </div>
        </header>

        {/* Content Body */}
        <main style={{ flex: 1, padding: '24px', overflowY: 'auto' }}>
          {children}
        </main>
      </div>
    </div>
  );
};
