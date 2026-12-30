"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { setUnauthorizedHandler } from "@/lib/api-client";

interface AuthContextValue {
  signOut: () => Promise<void>;
  handleUnauthorized: () => void;
  sessionEpoch: number;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export interface AuthBoundaryProps {
  children: ReactNode;
  redirectImpl?: (path: string) => void;
}

export function AuthBoundary({ children, redirectImpl }: AuthBoundaryProps) {
  const [sessionEpoch, setSessionEpoch] = useState(0);
  const redirectingRef = useRef(false);

  const navigateToLogin = useCallback(() => {
    if (redirectImpl) {
      redirectImpl("/login");
      return;
    }
    window.location.assign("/login");
  }, [redirectImpl]);

  const handleUnauthorized = useCallback(() => {
    if (redirectingRef.current) return;
    redirectingRef.current = true;
    setSessionEpoch((n) => n + 1);
    navigateToLogin();
  }, [navigateToLogin]);

  const signOut = useCallback(async () => {
    try {
      await fetch("/api/auth/logout", {
        method: "POST",
        headers: {
          "X-TokenGate-CSRF": "1",
          "Content-Type": "application/json",
        },
        cache: "no-store",
        credentials: "same-origin",
      });
    } finally {
      setSessionEpoch((n) => n + 1);
      navigateToLogin();
    }
  }, [navigateToLogin]);

  useEffect(() => {
    setUnauthorizedHandler(handleUnauthorized);
    return () => {
      setUnauthorizedHandler(null);
    };
  }, [handleUnauthorized]);

  return (
    <AuthContext.Provider value={{ signOut, handleUnauthorized, sessionEpoch }}>
      <div key={sessionEpoch}>{children}</div>
    </AuthContext.Provider>
  );
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within an AuthBoundary");
  }
  return ctx;
}
