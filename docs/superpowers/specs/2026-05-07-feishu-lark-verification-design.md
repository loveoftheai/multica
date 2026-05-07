# Feishu/Lark Verification Channel Design

Date: 2026-05-07

## Context

Multica currently supports email verification codes through Resend and an optional Google OAuth flow. The self-hosted login code path stores six-digit codes in `verification_code` keyed by `email`, then creates or logs in a `user` row whose canonical identity is still `user.email`.

Self-hosted deployments need an additional verification delivery channel that sends the same login code through Feishu/Lark IM. Operators must be able to use public Feishu, public Lark, or a private Feishu/Lark OpenAPI deployment. Existing email verification must remain available.

Relevant OpenAPI endpoints:

- Tenant token: `POST /open-apis/auth/v3/tenant_access_token/internal`
- User lookup: `POST /open-apis/contact/v3/users/batch_get_id?user_id_type=open_id`
- User detail fallback: `GET /open-apis/contact/v3/users/{open_id}?user_id_type=open_id`
- Message send: `POST /open-apis/im/v1/messages?receive_id_type=open_id`

## Decision

Multica account identity remains email-only. Feishu/Lark is only a verification delivery channel.

When a user chooses Feishu/Lark, the login input accepts either an email address or a mobile number. The backend resolves that identifier through Feishu/Lark, sends the code to the matched Feishu/Lark user, and stores the verification code against the resolved email. If a mobile number resolves to a Feishu/Lark user but the backend cannot obtain that user's email, login is rejected with an administrator-actionable configuration error. The user can still use the existing email code flow.

## Alternatives Considered

### Recommended: email remains canonical, Feishu/Lark is delivery only

This keeps existing user, invite, allowlist, analytics, and member logic unchanged. It adds a channel without a database identity migration and is the best shape for an upstreamable change.

### Add phone as a first-class Multica account identifier

This would make phone login feel direct, but it would require changes to `user`, invitations, signup allowlists, member matching, UI display, and migration semantics. It is too broad for this feature and would be harder to merge upstream.

### Use Feishu/Lark OAuth/SSO instead of code delivery

OAuth would be a separate sign-in method, not a replacement for verification-code delivery. It also has different setup requirements and does not solve the requested "send a code through Feishu/Lark" self-host flow.

## Configuration

Add server-side environment variables:

- `LARK_VERIFICATION_ENABLED`: set to `true` to show and accept Feishu/Lark verification.
- `LARK_APP_ID`: self-built Feishu/Lark app ID.
- `LARK_APP_SECRET`: self-built Feishu/Lark app secret.
- `LARK_OPENAPI_BASE_URL`: optional base URL. Defaults to `https://open.feishu.cn/open-apis`. Public Lark uses `https://open.larksuite.com/open-apis`. Private deployments set their own OpenAPI base URL.

The backend exposes `lark_verification_enabled` from `/api/config` only when the feature flag and required credentials are present. This lets web and desktop render the same shared login UI without rebuilding the frontend image.

Required Feishu/Lark app capabilities:

- Obtain a tenant access token for a self-built app.
- Obtain user ID by email or mobile number.
- Read the user's email field.
- Send IM messages as the app bot.

## Backend Flow

`POST /auth/send-code` remains backward compatible with existing `{ "email": "..." }` requests. It also accepts:

```json
{
  "identifier": "user@example.com or mobile",
  "channel": "email | lark"
}
```

Response shape adds optional fields while keeping the existing `message` field:

```json
{
  "message": "Verification code sent",
  "verification_id": "uuid",
  "delivery_channel": "email | lark",
  "destination": "email or masked Feishu/Lark recipient"
}
```

For `channel=email`, behavior remains the current email flow.

For `channel=lark`:

1. Validate Lark verification is configured.
2. Determine whether `identifier` is an email or mobile number.
3. Resolve the Feishu/Lark user with `batch_get_id`.
4. Ensure the resolved user has an email. If the batch response lacks email, call user detail as a fallback.
5. Normalize the resolved email and run the existing signup allowlist checks.
6. Apply the existing per-email 60-second code request rate limit.
7. Create the verification code row keyed by the resolved email.
8. Send a text IM to the resolved `open_id`.
9. Return the code row ID as `verification_id`.

`POST /auth/verify-code` remains backward compatible with existing `{ "email": "...", "code": "..." }` requests. It also accepts:

```json
{
  "verification_id": "uuid",
  "code": "123456"
}
```

When `verification_id` is present, the backend loads the unused, unexpired, not-locked verification row by ID and logs in or creates the user using the row's email. This avoids exposing a phone-resolved email to the browser before the user proves possession of the Feishu/Lark account.

## Frontend Flow

The shared `packages/views/auth/LoginPage` renders a compact channel selector only when `lark_verification_enabled` is true.

- Email channel: existing label, email input, current copy.
- Feishu/Lark channel: text input accepting email or mobile, and verification copy that says the code was sent through Feishu/Lark.

The auth store and API client will return the new send-code response. The login page stores `verification_id` and sends it to `verifyCode` when available. Old server responses and old clients remain compatible because email-based verification still works.

## Error Handling

User-facing errors stay generic enough to avoid account enumeration:

- Missing/disabled Lark config: "Feishu/Lark verification is not configured."
- User not found or bot cannot message user: "Could not send a Feishu/Lark verification code."
- Missing email field permission: "Feishu/Lark user email is unavailable. Ask the administrator to enable email field access or use email verification."
- OpenAPI timeout or non-zero response code: logged server-side with OpenAPI code/message, generic send failure client-side.

Secrets and verification codes are never logged except the existing local/dev email fallback when Resend is not configured. Feishu/Lark code delivery never prints codes to stdout.

## Testing

Backend tests:

- Existing email `SendCode`/`VerifyCode` tests continue to pass.
- `SendCode` rejects `channel=lark` when config is disabled.
- `SendCode` resolves an email identifier through a fake Lark service, stores a code by canonical email, and returns `verification_id`.
- `SendCode` resolves a mobile identifier, fetches email through fallback when needed, and sends through Lark.
- `SendCode` rejects mobile lookup when email cannot be obtained.
- `VerifyCode` accepts `verification_id` and creates/logs in the resolved email user.
- Wrong-code and brute-force attempt limits apply to verification-ID based verification.

Frontend tests:

- Login page keeps the existing email flow when Lark is disabled.
- Channel selector appears when Lark is enabled.
- Feishu/Lark channel submits `identifier` and `channel=lark`.
- Code verification uses `verification_id` when present.
- Resend preserves the selected channel.

Documentation/config tests:

- `.env.example`, self-host Compose, and auth setup docs include the new variables and public/private base URL examples.

## Implementation Notes

Use a small Go HTTP client in `server/internal/service` instead of adding the full Feishu/Lark SDK. The feature needs only token, user lookup, user detail, and message send endpoints, and a direct client keeps dependency and review surface small.

Cache `tenant_access_token` in memory until shortly before expiry. Normalize `LARK_OPENAPI_BASE_URL` so operators can provide either `https://open.feishu.cn` or `https://open.feishu.cn/open-apis`.

No database migration is required because `verification_code.id` already provides the opaque verification handle, and `verification_code.email` remains the canonical account identity.
