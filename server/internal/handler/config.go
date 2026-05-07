package handler

import (
	"net/http"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/service"
)

type AppConfig struct {
	CdnDomain string `json:"cdn_domain"`
	// Public auth config consumed by the web app at runtime so self-hosted
	// deployments do not need to rebuild the frontend image when operators
	// toggle signup or wire Google OAuth.
	AllowSignup              bool   `json:"allow_signup"`
	EmailVerificationEnabled bool   `json:"email_verification_enabled"`
	GoogleClientID           string `json:"google_client_id,omitempty"`
	LarkVerificationEnabled  bool   `json:"lark_verification_enabled"`

	// PostHog public config for the frontend. The key is the same Project
	// API Key the backend uses; returning it here (instead of baking it
	// into the frontend bundle via NEXT_PUBLIC_*) means self-hosted
	// instances — whose server returns an empty key — automatically
	// disable frontend event shipping too.
	PosthogKey  string `json:"posthog_key"`
	PosthogHost string `json:"posthog_host"`
}

// GetConfig is mounted on the public (unauthenticated) route group because
// the web app calls it before login to decide whether to render the Google
// sign-in button and signup UI. Only add fields here that are safe to expose
// to anonymous callers — never user- or tenant-scoped data.
func (h *Handler) GetConfig(w http.ResponseWriter, r *http.Request) {
	larkConfigured := service.LarkVerificationConfiguredFromEnv()
	config := AppConfig{
		AllowSignup:              os.Getenv("ALLOW_SIGNUP") != "false",
		EmailVerificationEnabled: emailVerificationEnabledFromEnv(larkConfigured),
		GoogleClientID:           os.Getenv("GOOGLE_CLIENT_ID"),
		LarkVerificationEnabled:  larkConfigured,
	}
	if h.Storage != nil {
		config.CdnDomain = h.Storage.CdnDomain()
	}

	// Re-read from env on every request so operators can rotate keys via
	// secret refresh without a server restart.
	if v := os.Getenv("ANALYTICS_DISABLED"); v != "true" && v != "1" {
		config.PosthogKey = os.Getenv("POSTHOG_API_KEY")
		config.PosthogHost = os.Getenv("POSTHOG_HOST")
		if config.PosthogHost == "" && config.PosthogKey != "" {
			config.PosthogHost = "https://us.i.posthog.com"
		}
	}

	writeJSON(w, http.StatusOK, config)
}

func emailVerificationEnabledFromEnv(larkConfigured bool) bool {
	return strings.TrimSpace(os.Getenv("RESEND_API_KEY")) != "" || !larkConfigured
}
