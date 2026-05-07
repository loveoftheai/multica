import { describe, expect, it, vi } from "vitest";
import type { ApiClient, SendCodeInput, VerifyCodeInput } from "../api/client";
import { ApiError } from "../api/client";
import type { StorageAdapter, User } from "../types";
import { createAuthStore } from "./store";

const fakeUser: User = {
  id: "u1",
  name: "Alice",
  email: "alice@example.com",
  avatar_url: null,
} as User;

function makeStorage(initial: Record<string, string> = {}): StorageAdapter & {
  snapshot: () => Record<string, string>;
} {
  const data = { ...initial };
  return {
    getItem: (k) => data[k] ?? null,
    setItem: (k, v) => {
      data[k] = v;
    },
    removeItem: (k) => {
      delete data[k];
    },
    snapshot: () => ({ ...data }),
  };
}

function makeApi(getMe: () => Promise<User>): ApiClient {
  return {
    setToken: vi.fn(),
    getMe,
    // Only the methods touched by store.initialize are needed. Cast to
    // ApiClient for type compatibility — the store treats it opaquely.
  } as unknown as ApiClient;
}

function makeLoginApi() {
  const sendCode = vi.fn<(input: string | SendCodeInput) => Promise<{ message: string; verification_id?: string }>>()
    .mockResolvedValue({ message: "Verification code sent", verification_id: "vc_1" });
  const verifyCode = vi.fn<(input: string | VerifyCodeInput, code?: string) => Promise<{ token: string; user: User }>>()
    .mockResolvedValue({ token: "login-token", user: fakeUser });
  const setToken = vi.fn();

  return {
    setToken,
    sendCode,
    verifyCode,
  } as unknown as ApiClient & {
    sendCode: typeof sendCode;
    verifyCode: typeof verifyCode;
    setToken: typeof setToken;
  };
}

describe("authStore.initialize — token mode", () => {
  it("keeps the stored token when getMe fails with a non-401 ApiError (e.g. 500)", async () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi(() =>
      Promise.reject(new ApiError("server error", 500, "Internal Server Error")),
    );
    const store = createAuthStore({ api, storage });

    await store.getState().initialize();

    expect(store.getState().user).toBeNull();
    expect(store.getState().isLoading).toBe(false);
    expect(storage.snapshot().multica_token).toBe("t");
  });

  it("keeps the stored token on a network failure (non-ApiError throw)", async () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi(() => Promise.reject(new TypeError("fetch failed")));
    const store = createAuthStore({ api, storage });

    await store.getState().initialize();

    expect(store.getState().user).toBeNull();
    expect(storage.snapshot().multica_token).toBe("t");
  });

  it("on 401, leaves storage cleanup to ApiClient.onUnauthorized and resets state", async () => {
    // Simulate the real path: ApiClient fires onUnauthorized on 401, which
    // removes the token from storage. The store's catch block must not
    // duplicate or short-circuit this — it should only reset in-memory
    // auth state.
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi(() => {
      storage.removeItem("multica_token"); // stand-in for onUnauthorized
      return Promise.reject(new ApiError("unauthorized", 401, "Unauthorized"));
    });
    const store = createAuthStore({ api, storage });

    await store.getState().initialize();

    expect(store.getState().user).toBeNull();
    expect(storage.snapshot().multica_token).toBeUndefined();
  });

  it("populates user when getMe succeeds", async () => {
    const storage = makeStorage({ multica_token: "t" });
    const api = makeApi(() => Promise.resolve(fakeUser));
    const store = createAuthStore({ api, storage });

    await store.getState().initialize();

    expect(store.getState().user).toEqual(fakeUser);
    expect(storage.snapshot().multica_token).toBe("t");
  });
});

describe("authStore login helpers", () => {
  it("passes lark send and verify payloads through to ApiClient", async () => {
    const storage = makeStorage();
    const api = makeLoginApi();
    const store = createAuthStore({ api, storage });

    const sendResp = await store.getState().sendCode({ identifier: "13800000000", channel: "lark" });
    const user = await store.getState().verifyCode({ verificationId: "vc_1", code: "123456" });

    expect(sendResp).toMatchObject({ verification_id: "vc_1" });
    expect(api.sendCode).toHaveBeenCalledWith({ identifier: "13800000000", channel: "lark" });
    expect(api.verifyCode).toHaveBeenCalledWith({ verificationId: "vc_1", code: "123456" });
    expect(api.setToken).toHaveBeenCalledWith("login-token");
    expect(storage.snapshot().multica_token).toBe("login-token");
    expect(user).toEqual(fakeUser);
  });
});
