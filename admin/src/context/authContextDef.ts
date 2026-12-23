import { createContext } from 'react';
import type { User } from 'firebase/auth';

export interface AuthContextType {
  user: User | null;
  idToken: string | null;
  loading: boolean;
  isAdmin: boolean;
  isCheckingAdmin: boolean;
  authError: string | null;
  signInWithGoogle: () => Promise<void>;
  signInWithEmail: (email: string, pass: string) => Promise<void>;
  requestOtp: (email: string) => Promise<void>;
  verifyOtp: (email: string, code: string) => Promise<void>;
  signOutUser: () => Promise<void>;
  refreshAdminStatus: () => Promise<void>;
  devModeActive: boolean;
  enableDevMode: (token?: string) => void;
  disableDevMode: () => void;
}

export const AuthContext = createContext<AuthContextType | null>(null);
