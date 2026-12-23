import React, { useState } from 'react';
import { AuthProvider } from './context/AuthContext';
import { useAuth } from './context/useAuth';
import { LoginView } from './components/LoginView';
import { UnauthorizedView } from './components/UnauthorizedView';
import { Layout } from './components/Layout';
import type { ActiveTab } from './components/Layout';
import { OverviewView } from './components/OverviewView';
import { RecommenderView } from './components/RecommenderView';
import { MerchandisingView } from './components/MerchandisingView';
import { AuditView } from './components/AuditView';
import { DiagnosticsView } from './components/DiagnosticsView';
import { RefreshCw, Shield } from 'lucide-react';

const AdminApp: React.FC = () => {
  const { user, loading, isAdmin, devModeActive } = useAuth();
  const [activeTab, setActiveTab] = useState<ActiveTab>('overview');

  if (loading) {
    return (
      <div style={{
        minHeight: '100vh',
        display: 'flex',
        flexDirection: 'column',
        alignItems: 'center',
        justifyContent: 'center',
        gap: '16px',
        color: 'var(--text-muted)'
      }}>
        <div style={{
          width: '56px',
          height: '56px',
          borderRadius: '16px',
          background: 'linear-gradient(135deg, #0284C7 0%, #38BDF8 50%, #6366F1 100%)',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          boxShadow: '0 8px 24px rgba(56, 189, 248, 0.35)',
          marginBottom: '8px'
        }}>
          <Shield size={28} color="#FFFFFF" />
        </div>
        <RefreshCw size={24} className="spinning" color="#38BDF8" />
        <span style={{ fontSize: '14px', fontWeight: 600 }}>Carregando BemolTok Admin...</span>
      </div>
    );
  }

  // Not logged in and not in dev bypass
  if (!user && !devModeActive) {
    return <LoginView />;
  }

  // Logged in, but unauthorized by Go BFF
  if (!isAdmin) {
    return <UnauthorizedView />;
  }

  // Authenticated Admin
  return (
    <Layout activeTab={activeTab} setActiveTab={setActiveTab}>
      {activeTab === 'overview' && <OverviewView onNavigate={setActiveTab} />}
      {activeTab === 'recommender' && <RecommenderView />}
      {activeTab === 'merchandising' && <MerchandisingView />}
      {activeTab === 'audit' && <AuditView />}
      {activeTab === 'diagnostics' && <DiagnosticsView />}
    </Layout>
  );
};

export default function App() {
  return (
    <AuthProvider>
      <AdminApp />
    </AuthProvider>
  );
}
