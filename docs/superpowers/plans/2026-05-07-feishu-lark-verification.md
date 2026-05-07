# Feishu/Lark Verification Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add a self-host configurable Feishu/Lark verification-code delivery channel while preserving Multica's existing email identity and email verification flow.

**Architecture:** Keep `user.email` as the canonical identity. Add a focused Go Lark OpenAPI client in `server/internal/service`, wire it into the existing auth handler as a second delivery channel, and expose a public runtime config flag so shared web/desktop login UI can render a channel selector. Use `verification_code.id` as an opaque `verification_id` for phone-originated logins so the browser never receives a resolved email before code verification.

**Tech Stack:** Go backend with Chi/sqlc/pgx, TypeScript React shared views with Zustand auth/config stores, Vitest frontend tests, Go tests via Docker when local Go is unavailable.

---

## File Structure

- Create `server/internal/service/lark_verification.go`: Feishu/Lark OpenAPI client, env parsing, token cache, recipient resolution, message sending, typed errors.
- Create `server/internal/service/lark_verification_test.go`: unit tests for base URL normalization, disabled config, HTTP contract, mobile email fallback, and message payloads.
- Modify `server/internal/handler/handler.go`: add injectable Lark verification interface field with default env-backed service.
- Modify `server/internal/handler/auth.go`: extend send/verify request parsing, channel handling, verification-id lookup, and response fields.
- Modify `server/pkg/db/queries/verification_code.sql`: add `GetVerificationCodeByID` query for opaque verification handles.
- Regenerate `server/pkg/db/generated/verification_code.sql.go`.
- Modify `server/internal/handler/handler_test.go`: handler tests for Lark channel and verification-id login.
- Modify `server/internal/handler/config.go` and `server/internal/handler/config_test.go`: expose `lark_verification_enabled`.
- Modify `packages/core/api/client.ts` and `packages/core/api/client.test.ts`: typed send/verify contracts for channel and verification id.
- Modify `packages/core/auth/store.ts` and `packages/core/auth/store.test.ts`: pass through send/verify options and preserve existing call style.
- Modify `packages/core/config/index.ts` and `packages/core/platform/auth-initializer.tsx`: store runtime Lark flag.
- Modify `packages/views/auth/login-page.tsx`, `packages/views/auth/login-page.test.tsx`, `packages/views/locales/en/auth.json`, and `packages/views/locales/zh-Hans/auth.json`: channel selector, copy, verification id state, resend behavior.
- Modify `apps/web/app/(auth)/login/page.tsx` and `apps/desktop/src/renderer/src/pages/login.tsx`: pass runtime flag into shared login view.
- Modify `.env.example`, `docker-compose.selfhost.yml`, `apps/docs/content/docs/auth-setup.mdx`, `apps/docs/content/docs/auth-setup.zh.mdx`, `apps/docs/content/docs/environment-variables.mdx`, and `apps/docs/content/docs/environment-variables.zh.mdx`: document configuration.

## Task 1: Lark Service Contract

**Files:**
- Create: `server/internal/service/lark_verification.go`
- Create: `server/internal/service/lark_verification_test.go`

- [ ] **Step 1: Write failing service tests**

Add tests that assert:

```go
func TestNormalizeLarkOpenAPIBaseURL(t *testing.T) {
	got := normalizeLarkOpenAPIBaseURL("https://open.larksuite.com")
	if got != "https://open.larksuite.com/open-apis" {
		t.Fatalf("want normalized open-apis URL, got %q", got)
	}
}

func TestLarkVerificationConfiguredFromEnv(t *testing.T) {
	t.Setenv("LARK_VERIFICATION_ENABLED", "true")
	t.Setenv("LARK_APP_ID", "cli_test")
	t.Setenv("LARK_APP_SECRET", "secret")
	if !LarkVerificationConfiguredFromEnv() {
		t.Fatal("expected enabled config")
	}
}

func TestLarkVerificationResolveMobileFallsBackToUserDetailEmail(t *testing.T) {
	// httptest server returns token, batch_get_id with open_id only,
	// then user detail containing email. Expect ResolveRecipient to return
	// Email "alice@example.com" and OpenID "ou_alice".
}

func TestLarkVerificationSendMessagePostsTextPayload(t *testing.T) {
	// httptest server asserts POST /open-apis/im/v1/messages?receive_id_type=open_id
	// with receive_id "ou_alice", msg_type "text", and JSON-string content containing code.
}
```

- [ ] **Step 2: Run tests to verify RED**

Run:

```bash
docker run --rm -v "$PWD/server:/workspace" -w /workspace golang:1.26.1 go test ./internal/service -run 'TestLarkVerification|TestNormalizeLark' -count=1
```

Expected: compile failure because `LarkVerificationConfiguredFromEnv`, `normalizeLarkOpenAPIBaseURL`, and the service types do not exist.

- [ ] **Step 3: Implement minimal Lark service**

Implement:

```go
type LarkRecipient struct {
	Email       string
	OpenID      string
	Destination string
}

type LarkVerificationService struct {
	appID, appSecret, baseURL string
	client *http.Client
	token string
	tokenExpiresAt time.Time
}

func LarkVerificationConfiguredFromEnv() bool
func NewLarkVerificationServiceFromEnv() *LarkVerificationService
func NewLarkVerificationService(cfg LarkVerificationConfig) *LarkVerificationService
func (s *LarkVerificationService) Configured() bool
func (s *LarkVerificationService) ResolveRecipient(ctx context.Context, identifier string) (LarkRecipient, error)
func (s *LarkVerificationService) SendVerificationCode(ctx context.Context, recipient LarkRecipient, code string) error
```

Use direct JSON HTTP calls and typed sentinel errors:

```go
var (
	ErrLarkVerificationNotConfigured = errors.New("lark verification is not configured")
	ErrLarkRecipientNotFound = errors.New("lark recipient not found")
	ErrLarkRecipientEmailUnavailable = errors.New("lark recipient email unavailable")
)
```

- [ ] **Step 4: Run tests to verify GREEN**

Run the same Docker Go test command. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add server/internal/service/lark_verification.go server/internal/service/lark_verification_test.go
git commit -m "feat(auth): add lark verification service"
```

## Task 2: Backend Auth Handler

**Files:**
- Modify: `server/internal/handler/handler.go`
- Modify: `server/internal/handler/auth.go`
- Modify: `server/pkg/db/queries/verification_code.sql`
- Regenerate: `server/pkg/db/generated/verification_code.sql.go`
- Modify: `server/internal/handler/handler_test.go`
- Modify: `server/internal/handler/config.go`
- Modify: `server/internal/handler/config_test.go`

- [ ] **Step 1: Write failing handler tests**

Add a fake Lark verifier:

```go
type fakeLarkVerification struct {
	recipient service.LarkRecipient
	resolveErr error
	sendErr error
	sentCode string
	sentIdentifier string
}

func (f *fakeLarkVerification) Configured() bool { return f.resolveErr != service.ErrLarkVerificationNotConfigured }
func (f *fakeLarkVerification) ResolveRecipient(ctx context.Context, identifier string) (service.LarkRecipient, error) {
	f.sentIdentifier = identifier
	return f.recipient, f.resolveErr
}
func (f *fakeLarkVerification) SendVerificationCode(ctx context.Context, recipient service.LarkRecipient, code string) error {
	f.sentCode = code
	return f.sendErr
}
```

Add tests:

```go
func TestSendCodeLarkStoresCodeByResolvedEmail(t *testing.T)
func TestSendCodeLarkRejectsUnavailableEmail(t *testing.T)
func TestVerifyCodeByVerificationID(t *testing.T)
func TestVerifyCodeByVerificationIDWrongCodeIncrementsAttempts(t *testing.T)
func TestGetConfigIncludesLarkVerificationEnabled(t *testing.T)
```

- [ ] **Step 2: Run tests to verify RED**

Run:

```bash
docker run --rm -v "$PWD/server:/workspace" -w /workspace golang:1.26.1 go test ./internal/handler -run 'TestSendCodeLark|TestVerifyCodeByVerificationID|TestGetConfigIncludesLark' -count=1
```

Expected: compile failure or failing assertions because handler does not support Lark channel, verification IDs, or config flag.

- [ ] **Step 3: Add DB query and regenerate sqlc**

Append to `server/pkg/db/queries/verification_code.sql`:

```sql
-- name: GetVerificationCodeByID :one
SELECT * FROM verification_code
WHERE id = $1
  AND used = FALSE
  AND expires_at > now()
  AND attempts < 5
LIMIT 1;
```

Regenerate:

```bash
docker run --rm -v "$PWD/server:/src" -w /src sqlc/sqlc:1.30.0 generate
```

- [ ] **Step 4: Implement handler support**

Add an interface field in `handler.go`, defaulted in `New`:

```go
type LarkVerification interface {
	Configured() bool
	ResolveRecipient(context.Context, string) (service.LarkRecipient, error)
	SendVerificationCode(context.Context, service.LarkRecipient, string) error
}
```

Extend `SendCodeRequest`, `VerifyCodeRequest`, and add `SendCodeResponse`. `SendCode` branches on `channel`, calls the existing email flow for email, and for Lark resolves recipient, runs existing signup checks, stores the code by resolved email, sends IM, and returns `verification_id`.

Extend `VerifyCode` so `verification_id` loads `GetVerificationCodeByID`; otherwise it keeps the existing email lookup.

Expose `lark_verification_enabled` in `AppConfig` using `service.LarkVerificationConfiguredFromEnv()`.

- [ ] **Step 5: Run handler tests to verify GREEN**

Run the same Docker Go test command. Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add server/internal/handler/handler.go server/internal/handler/auth.go server/internal/handler/config.go server/internal/handler/config_test.go server/internal/handler/handler_test.go server/pkg/db/queries/verification_code.sql server/pkg/db/generated/verification_code.sql.go
git commit -m "feat(auth): support lark verification codes"
```

## Task 3: Core API/Auth Contracts

**Files:**
- Modify: `packages/core/api/client.ts`
- Modify: `packages/core/api/client.test.ts`
- Modify: `packages/core/auth/store.ts`
- Modify: `packages/core/auth/store.test.ts`
- Modify: `packages/core/config/index.ts`
- Modify: `packages/core/platform/auth-initializer.tsx`

- [ ] **Step 1: Install frontend dependencies if missing**

Run:

```bash
corepack pnpm install --frozen-lockfile
```

Expected: dependencies installed without lockfile changes.

- [ ] **Step 2: Write failing TypeScript tests**

Add API client contract tests:

```ts
it("sends lark verification channel payload", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({
    message: "Verification code sent",
    verification_id: "vc-1",
    delivery_channel: "lark",
  }), { status: 200, headers: { "Content-Type": "application/json" } }));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  await client.sendCode({ identifier: "13800000000", channel: "lark" });
  expect(fetchMock.mock.calls[0][1].body).toBe(JSON.stringify({
    identifier: "13800000000",
    channel: "lark",
  }));
});

it("verifies by verification id", async () => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({ token: "t", user: fakeUser }), { status: 200 }));
  vi.stubGlobal("fetch", fetchMock);
  const client = new ApiClient("https://api.example.test");
  await client.verifyCode({ verificationId: "vc-1", code: "123456" });
  expect(fetchMock.mock.calls[0][1].body).toBe(JSON.stringify({
    verification_id: "vc-1",
    code: "123456",
  }));
});
```

Add auth store tests for object-style `sendCode` and `verifyCode`.

- [ ] **Step 3: Run tests to verify RED**

Run:

```bash
corepack pnpm --filter @multica/core exec vitest run api/client.test.ts auth/store.test.ts
```

Expected: FAIL because methods only accept positional email/code.

- [ ] **Step 4: Implement API/auth/config types**

Add:

```ts
export type VerificationChannel = "email" | "lark";
export interface SendCodeInput { email?: string; identifier?: string; channel?: VerificationChannel }
export interface SendCodeResponse { message: string; verification_id?: string; delivery_channel?: VerificationChannel; destination?: string }
export interface VerifyCodeInput { email?: string; verificationId?: string; code: string }
```

Keep overload-compatible convenience:

```ts
async sendCode(input: string | SendCodeInput): Promise<SendCodeResponse>
async verifyCode(emailOrInput: string | VerifyCodeInput, code?: string): Promise<LoginResponse>
```

Add `larkVerificationEnabled` to config store and auth initializer.

- [ ] **Step 5: Run tests to verify GREEN**

Run the same Vitest command. Expected: PASS.

- [ ] **Step 6: Commit**

```bash
git add packages/core/api/client.ts packages/core/api/client.test.ts packages/core/auth/store.ts packages/core/auth/store.test.ts packages/core/config/index.ts packages/core/platform/auth-initializer.tsx
git commit -m "feat(auth): add verification channel client contracts"
```

## Task 4: Shared Login UI

**Files:**
- Modify: `packages/views/auth/login-page.tsx`
- Modify: `packages/views/auth/login-page.test.tsx`
- Modify: `packages/views/locales/en/auth.json`
- Modify: `packages/views/locales/zh-Hans/auth.json`
- Modify: `apps/web/app/(auth)/login/page.tsx`
- Modify: `apps/desktop/src/renderer/src/pages/login.tsx`

- [ ] **Step 1: Write failing UI tests**

Add tests:

```ts
it("shows Feishu/Lark channel when enabled", () => {
  renderWithI18n(<LoginPage onSuccess={onSuccess} larkVerificationEnabled />);
  expect(screen.getByRole("button", { name: /feishu\/lark/i })).toBeInTheDocument();
});

it("submits lark identifier and verifies with verification id", async () => {
  mockSendCode.mockResolvedValueOnce({ verification_id: "vc-1", delivery_channel: "lark" });
  mockVerifyCode.mockResolvedValueOnce(undefined);
  renderWithI18n(<LoginPage onSuccess={onSuccess} larkVerificationEnabled />);
  const user = userEvent.setup();
  await user.click(screen.getByRole("button", { name: /feishu\/lark/i }));
  await user.type(screen.getByLabelText(/email or mobile/i), "13800000000");
  await user.click(screen.getByRole("button", { name: /continue/i }));
  await waitFor(() => expect(screen.getByText(/check feishu\/lark/i)).toBeInTheDocument());
  await user.type(getOTPInput(), "123456");
  await waitFor(() => expect(mockVerifyCode).toHaveBeenCalledWith({ verificationId: "vc-1", code: "123456" }));
});
```

- [ ] **Step 2: Run tests to verify RED**

Run:

```bash
corepack pnpm --filter @multica/views exec vitest run auth/login-page.test.tsx
```

Expected: FAIL because the prop and UI do not exist.

- [ ] **Step 3: Implement UI**

Add `larkVerificationEnabled?: boolean` prop. Track:

```ts
const [channel, setChannel] = useState<"email" | "lark">("email");
const [identifier, setIdentifier] = useState("");
const [verificationId, setVerificationId] = useState<string | null>(null);
```

When email channel is selected, keep existing copy and `type="email"`. When Lark is selected, use text input, label "Email or mobile", and call:

```ts
const result = await useAuthStore.getState().sendCode(
  channel === "lark" ? { identifier, channel: "lark" } : email,
);
setVerificationId(result?.verification_id ?? null);
```

On verify, call object-style verification when `verificationId` exists, including the CLI path.

Pass `larkVerificationEnabled` from web and desktop using `useConfigStore`.

- [ ] **Step 4: Run tests to verify GREEN**

Run the same views Vitest command. Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add packages/views/auth/login-page.tsx packages/views/auth/login-page.test.tsx packages/views/locales/en/auth.json packages/views/locales/zh-Hans/auth.json 'apps/web/app/(auth)/login/page.tsx' apps/desktop/src/renderer/src/pages/login.tsx
git commit -m "feat(auth): add lark channel to login UI"
```

## Task 5: Self-Host Configuration Docs

**Files:**
- Modify: `.env.example`
- Modify: `docker-compose.selfhost.yml`
- Modify: `apps/docs/content/docs/auth-setup.mdx`
- Modify: `apps/docs/content/docs/auth-setup.zh.mdx`
- Modify: `apps/docs/content/docs/environment-variables.mdx`
- Modify: `apps/docs/content/docs/environment-variables.zh.mdx`

- [ ] **Step 1: Update docs/config**

Document:

```env
LARK_VERIFICATION_ENABLED=false
LARK_APP_ID=
LARK_APP_SECRET=
LARK_OPENAPI_BASE_URL=https://open.feishu.cn/open-apis
# Public Lark: https://open.larksuite.com/open-apis
# Private Feishu/Lark: set your private OpenAPI base URL.
```

Explain that email remains the Multica account identity and mobile lookup requires Feishu/Lark email field access.

- [ ] **Step 2: Run docs/config checks**

Run:

```bash
rg -n "LARK_VERIFICATION_ENABLED|LARK_OPENAPI_BASE_URL" .env.example docker-compose.selfhost.yml apps/docs/content/docs/auth-setup.mdx apps/docs/content/docs/auth-setup.zh.mdx apps/docs/content/docs/environment-variables.mdx apps/docs/content/docs/environment-variables.zh.mdx
```

Expected: every listed file contains relevant configuration.

- [ ] **Step 3: Commit**

```bash
git add .env.example docker-compose.selfhost.yml apps/docs/content/docs/auth-setup.mdx apps/docs/content/docs/auth-setup.zh.mdx apps/docs/content/docs/environment-variables.mdx apps/docs/content/docs/environment-variables.zh.mdx
git commit -m "docs: document lark verification setup"
```

## Task 6: Final Verification

**Files:**
- All modified files.

- [ ] **Step 1: Format Go**

Run:

```bash
docker run --rm -v "$PWD/server:/workspace" -w /workspace golang:1.26.1 gofmt -w internal/service/lark_verification.go internal/service/lark_verification_test.go internal/handler/handler.go internal/handler/auth.go internal/handler/config.go internal/handler/config_test.go internal/handler/handler_test.go pkg/db/generated/verification_code.sql.go
```

- [ ] **Step 2: Run focused Go tests**

Run:

```bash
docker run --rm -v "$PWD/server:/workspace" -w /workspace golang:1.26.1 go test ./internal/service ./internal/handler -run 'TestLarkVerification|TestNormalizeLark|TestSendCodeLark|TestVerifyCodeByVerificationID|TestGetConfigIncludesLark|TestSendCode$|TestVerifyCode$' -count=1
```

Expected: PASS or a clear database-unavailable skip from existing handler `TestMain`.

- [ ] **Step 3: Run focused frontend tests**

Run:

```bash
corepack pnpm --filter @multica/core exec vitest run api/client.test.ts auth/store.test.ts
corepack pnpm --filter @multica/views exec vitest run auth/login-page.test.tsx
```

Expected: PASS.

- [ ] **Step 4: Run typecheck if dependencies are available**

Run:

```bash
corepack pnpm typecheck
```

Expected: PASS.

- [ ] **Step 5: Inspect diff**

Run:

```bash
git status --short
git diff --stat HEAD
```

Expected: only intended files changed and all changes committed or ready for final commit.
