import { createStore } from "zustand/vanilla";
import { useStore } from "zustand";

interface ConfigState {
  cdnDomain: string;
  allowSignup: boolean;
  authConfigLoaded: boolean;
  emailVerificationEnabled: boolean;
  googleClientId: string;
  larkVerificationEnabled: boolean;
  setCdnDomain: (domain: string) => void;
  setAuthConfig: (config: {
    allowSignup: boolean;
    emailVerificationEnabled?: boolean;
    googleClientId?: string;
    larkVerificationEnabled?: boolean;
  }) => void;
  markAuthConfigLoaded: () => void;
}

export const configStore = createStore<ConfigState>((set) => ({
  cdnDomain: "",
  allowSignup: true,
  authConfigLoaded: false,
  emailVerificationEnabled: true,
  googleClientId: "",
  larkVerificationEnabled: false,
  setCdnDomain: (domain) => set({ cdnDomain: domain }),
  setAuthConfig: ({
    allowSignup,
    emailVerificationEnabled = true,
    googleClientId = "",
    larkVerificationEnabled = false,
  }) =>
    set({
      allowSignup,
      authConfigLoaded: true,
      emailVerificationEnabled,
      googleClientId,
      larkVerificationEnabled,
    }),
  markAuthConfigLoaded: () => set({ authConfigLoaded: true }),
}));

export function useConfigStore(): ConfigState;
export function useConfigStore<T>(selector: (state: ConfigState) => T): T;
export function useConfigStore<T>(selector?: (state: ConfigState) => T) {
  return useStore(configStore, selector as (state: ConfigState) => T);
}
