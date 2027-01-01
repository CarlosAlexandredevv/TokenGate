"use client";

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
} from "react";

const SESSION_KEY_URL = "tokengate.gatewayUrl";
const SESSION_KEY_ADMIN = "tokengate.adminKey";
const SESSION_KEY_DEMO = "tokengate.demoMode";

const DEFAULT_GATEWAY_URL =
  process.env.NEXT_PUBLIC_GATEWAY_URL?.trim() || "http://localhost:8080";

interface SessionContextValue {
  gatewayUrl: string;
  adminApiKey: string;
  demoMode: boolean;
  hydrated: boolean;
  settingsOpen: boolean;
  setSettingsOpen: (open: boolean) => void;
  saveConnection: (url: string, adminKey: string, persistInSession: boolean) => void;
  setDemoMode: (enabled: boolean) => void;
  clearCredentials: () => void;
}

const SessionContext = createContext<SessionContextValue | null>(null);

export function SessionProvider({ children }: { children: React.ReactNode }) {
  const [gatewayUrl, setGatewayUrl] = useState(DEFAULT_GATEWAY_URL);
  const [adminApiKey, setAdminApiKey] = useState("");
  const [demoMode, setDemoModeState] = useState(false);
  const [hydrated, setHydrated] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);

  useEffect(() => {
    try {
      const savedUrl = sessionStorage.getItem(SESSION_KEY_URL);
      const savedKey = sessionStorage.getItem(SESSION_KEY_ADMIN);
      const savedDemo = sessionStorage.getItem(SESSION_KEY_DEMO);
      if (savedUrl) setGatewayUrl(savedUrl);
      if (savedKey) setAdminApiKey(savedKey);
      if (savedDemo === "true") setDemoModeState(true);
    } catch {
      // sessionStorage unavailable
    } finally {
      setHydrated(true);
    }
  }, []);

  const saveConnection = useCallback(
    (url: string, adminKey: string, persistInSession: boolean) => {
      const cleanUrl = url.trim().replace(/\/+$/, "") || DEFAULT_GATEWAY_URL;
      const cleanKey = adminKey.trim();
      setGatewayUrl(cleanUrl);
      setAdminApiKey(cleanKey);
      if (cleanKey) {
        setDemoModeState(false);
      }
      try {
        sessionStorage.setItem(SESSION_KEY_URL, cleanUrl);
        if (persistInSession && cleanKey) {
          sessionStorage.setItem(SESSION_KEY_ADMIN, cleanKey);
        } else {
          sessionStorage.removeItem(SESSION_KEY_ADMIN);
        }
        if (cleanKey) {
          sessionStorage.setItem(SESSION_KEY_DEMO, "false");
        }
      } catch {
        // Ignore storage errors
      }
    },
    [],
  );

  const setDemoMode = useCallback((enabled: boolean) => {
    setDemoModeState(enabled);
    try {
      sessionStorage.setItem(SESSION_KEY_DEMO, enabled ? "true" : "false");
    } catch {
      // Ignore storage errors
    }
  }, []);

  const clearCredentials = useCallback(() => {
    setAdminApiKey("");
    try {
      sessionStorage.removeItem(SESSION_KEY_ADMIN);
    } catch {
      // Ignore storage errors
    }
  }, []);

  const value = useMemo(
    () => ({
      gatewayUrl,
      adminApiKey,
      demoMode,
      hydrated,
      settingsOpen,
      setSettingsOpen,
      saveConnection,
      setDemoMode,
      clearCredentials,
    }),
    [
      gatewayUrl,
      adminApiKey,
      demoMode,
      hydrated,
      settingsOpen,
      saveConnection,
      setDemoMode,
      clearCredentials,
    ],
  );

  return (
    <SessionContext.Provider value={value}>{children}</SessionContext.Provider>
  );
}

export function useSession() {
  const ctx = useContext(SessionContext);
  if (!ctx) {
    throw new Error("useSession must be used within SessionProvider");
  }
  return ctx;
}
