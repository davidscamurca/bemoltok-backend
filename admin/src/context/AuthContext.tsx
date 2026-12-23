import React, { useEffect, useState, useCallback } from 'react';
import type { User } from 'firebase/auth';
import { 
  onAuthStateChanged, 
  signInWithPopup, 
  signInWithEmailAndPassword,
  signInWithCustomToken,
  signOut as firebaseSignOut 
} from 'firebase/auth';
import { auth, googleProvider } from '../firebase';
import { api } from '../services/api';
import { AuthContext } from './authContextDef';

export const AuthProvider: React.FC<{ children: React.ReactNode }> = ({ children }) => {
  const [user, setUser] = useState<User | null>(null);
  const [idToken, setIdToken] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [isAdmin, setIsAdmin] = useState(false);
  const [isCheckingAdmin, setIsCheckingAdmin] = useState(false);
  const [authError, setAuthError] = useState<string | null>(null);
  const [devModeActive, setDevModeActive] = useState<boolean>(() => {
    return import.meta.env.DEV && localStorage.getItem('bemoltok_dev_admin_active') === 'true';
  });

  const checkAdmin = useCallback(async (token: string, currentUser?: User | null) => {
    setIsCheckingAdmin(true);
    setAuthError(null);

    // Dev bypass only permitted in local Vite dev mode
    if (import.meta.env.DEV && localStorage.getItem('bemoltok_dev_admin_active') === 'true') {
      setIsAdmin(true);
      setIsCheckingAdmin(false);
      return;
    }

    try {
      const ok = await api.checkAdminAccess(token);
      if (ok) {
        setIsAdmin(true);
      } else {
        setIsAdmin(false);
        setAuthError(
          `O usuário ${currentUser?.email || 'atual'} não possui permissão de administrador no backend.`
        );
      }
    } catch (err) {
      console.warn('Erro ao verificar permissão admin:', err);
      // In local dev without live Firestore users, if backend is reachable we inform the user
      setIsAdmin(false);
      setAuthError('Não foi possível verificar status de administrador com o backend.');
    } finally {
      setIsCheckingAdmin(false);
    }
  }, []);

  useEffect(() => {
    const unsubscribe = onAuthStateChanged(auth, async (currentUser) => {
      setUser(currentUser);
      setAuthError(null);

      if (currentUser) {
        try {
          const token = await currentUser.getIdToken();
          setIdToken(token);
          await checkAdmin(token, currentUser);
        } catch (err) {
          console.error('Falha ao obter ID token:', err);
          setIdToken(null);
          setIsAdmin(false);
        }
      } else {
        setIdToken(null);
        setIsAdmin(devModeActive);
      }

      setLoading(false);
    });

    return () => unsubscribe();
  }, [checkAdmin, devModeActive]);

  const signInWithGoogle = async () => {
    setAuthError(null);
    try {
      await signInWithPopup(auth, googleProvider);
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Falha ao autenticar com Google';
      setAuthError(message);
      throw err;
    }
  };

  const signInWithEmail = async (email: string, pass: string) => {
    setAuthError(null);
    try {
      await signInWithEmailAndPassword(auth, email, pass);
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Falha ao autenticar com e-mail e senha';
      setAuthError(message);
      throw err;
    }
  };

  const requestOtp = async (email: string) => {
    setAuthError(null);
    const res = await api.requestAdminOtp(email);
    if (res.error) {
      setAuthError(res.error);
      throw new Error(res.error);
    }
  };

  const verifyOtp = async (email: string, code: string) => {
    setAuthError(null);
    const res = await api.verifyAdminOtp(email, code);
    if (res.error || !res.data?.custom_token) {
      const msg = res.error || 'Código inválido ou expirado';
      setAuthError(msg);
      throw new Error(msg);
    }
    try {
      await signInWithCustomToken(auth, res.data.custom_token);
    } catch (err: unknown) {
      const message = err instanceof Error ? err.message : 'Falha ao iniciar sessão no Firebase';
      setAuthError(message);
      throw err;
    }
  };

  const signOutUser = async () => {
    setAuthError(null);
    try {
      await firebaseSignOut(auth);
      setUser(null);
      setIdToken(null);
      setIsAdmin(false);
      localStorage.removeItem('bemoltok_dev_admin_active');
      localStorage.removeItem('bemoltok_dev_admin_token');
      setDevModeActive(false);
    } catch (err) {
      console.error('Falha ao deslogar:', err);
    }
  };

  const refreshAdminStatus = async () => {
    if (idToken) {
      await checkAdmin(idToken, user);
    }
  };

  const enableDevMode = (customToken?: string) => {
    if (!import.meta.env.DEV) return;
    const token = customToken || 'bemoltok-dev-admin-override';
    localStorage.setItem('bemoltok_dev_admin_active', 'true');
    localStorage.setItem('bemoltok_dev_admin_token', token);
    setDevModeActive(true);
    setIsAdmin(true);
  };

  const disableDevMode = () => {
    localStorage.removeItem('bemoltok_dev_admin_active');
    localStorage.removeItem('bemoltok_dev_admin_token');
    setDevModeActive(false);
    if (!user) {
      setIsAdmin(false);
    } else if (idToken) {
      checkAdmin(idToken, user);
    }
  };

  return (
    <AuthContext.Provider
      value={{
        user,
        idToken,
        loading,
        isAdmin,
        isCheckingAdmin,
        authError,
        signInWithGoogle,
        signInWithEmail,
        requestOtp,
        verifyOtp,
        signOutUser,
        refreshAdminStatus,
        devModeActive,
        enableDevMode,
        disableDevMode,
      }}
    >
      {children}
    </AuthContext.Provider>
  );
};

