import { useQuery, useQueryClient } from "@tanstack/react-query";
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { api, refreshAccess, session, unwrap, type Schemas } from "@/api/client";

export type Profile = Schemas["Profile"];
export type Permission = Schemas["PermissionName"];

type Status = "booting" | "anonymous" | "signed-in";

interface Auth {
  status: Status;
  profile: Profile | undefined;
  /** Store tokens from login or MFA verification and load the profile. */
  signedIn: (t: Schemas["TokenPair"]) => Promise<void>;
  signOut: () => Promise<void>;
  can: (p: Permission) => boolean;
  isStaff: boolean;
  isReseller: boolean;
}

const Ctx = createContext<Auth | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const qc = useQueryClient();
  const [status, setStatus] = useState<Status>("booting");

  // On load, the refresh cookie (if any) restores the session.
  useEffect(() => {
    let live = true;
    if (!session.mayResume()) {
      setStatus("anonymous");
      return;
    }
    void refreshAccess().then((ok) => live && setStatus(ok ? "signed-in" : "anonymous"));
    return () => {
      live = false;
    };
  }, []);

  useEffect(() => {
    const off = session.onExpired(() => {
      qc.clear();
      setStatus("anonymous");
    });
    return () => {
      off();
    };
  }, [qc]);

  const profile = useQuery({
    queryKey: ["profile"],
    queryFn: () => unwrap(api.GET("/api/v1/profile")).then((r) => r.data),
    enabled: status === "signed-in",
    staleTime: 60_000,
  });

  const signedIn = useCallback(
    async (t: Schemas["TokenPair"]) => {
      session.set(t.access_token, t.access_token_expires_at);
      qc.clear();
      await qc.fetchQuery({ queryKey: ["profile"], queryFn: () => unwrap(api.GET("/api/v1/profile")).then((r) => r.data) });
      setStatus("signed-in");
    },
    [qc],
  );

  const signOut = useCallback(async () => {
    try {
      await api.POST("/api/v1/auth/logout");
    } finally {
      session.clear();
      qc.clear();
      setStatus("anonymous");
    }
  }, [qc]);

  const value = useMemo<Auth>(() => {
    const p = profile.data;
    const perms = new Set(p?.permissions ?? []);
    return {
      status: status === "signed-in" && !p ? "booting" : status,
      profile: p,
      signedIn,
      signOut,
      can: (x) => perms.has(x),
      isStaff: perms.size > 0,
      isReseller: !!p?.roles.includes("reseller"),
    };
  }, [status, profile.data, signedIn, signOut]);

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useAuth(): Auth {
  const a = useContext(Ctx);
  if (!a) throw new Error("useAuth outside AuthProvider");
  return a;
}

/**
 * Two-factor authentication as the API's RequireMFA sees it: an
 * authenticator app on the account, or a session started with a passkey
 * (ADR-0043). Staff need it; for resellers it is optional (ADR-0046).
 */
export function hasSecondFactor(p: Pick<Profile, "mfa_enabled" | "passkey_session"> | undefined): boolean {
  return !!p && (p.mfa_enabled || p.passkey_session);
}
