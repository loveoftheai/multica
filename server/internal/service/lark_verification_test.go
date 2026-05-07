package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestNormalizeLarkOpenAPIBaseURL(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "bare feishu host",
			in:   "https://open.feishu.cn",
			want: "https://open.feishu.cn/open-apis",
		},
		{
			name: "bare lark host with trailing slash",
			in:   "https://open.larksuite.com/",
			want: "https://open.larksuite.com/open-apis",
		},
		{
			name: "already open apis",
			in:   "https://private.example.com/open-apis/",
			want: "https://private.example.com/open-apis",
		},
		{
			name: "empty defaults to feishu",
			in:   "",
			want: "https://open.feishu.cn/open-apis",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := normalizeLarkOpenAPIBaseURL(tt.in)
			if got != tt.want {
				t.Fatalf("normalizeLarkOpenAPIBaseURL(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestLarkVerificationConfiguredFromEnv(t *testing.T) {
	t.Setenv("LARK_VERIFICATION_ENABLED", "true")
	t.Setenv("LARK_APP_ID", "cli_test")
	t.Setenv("LARK_APP_SECRET", "secret")

	if !LarkVerificationConfiguredFromEnv() {
		t.Fatal("expected lark verification to be configured")
	}
}

func TestLarkVerificationConfiguredFromEnvRequiresFlagAndCredentials(t *testing.T) {
	t.Setenv("LARK_VERIFICATION_ENABLED", "true")
	t.Setenv("LARK_APP_ID", "cli_test")
	t.Setenv("LARK_APP_SECRET", "")

	if LarkVerificationConfiguredFromEnv() {
		t.Fatal("expected missing secret to disable lark verification")
	}
}

func TestLarkVerificationIncludesAPIErrorBodyOnHTTPFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			w.WriteHeader(http.StatusBadRequest)
			writeLarkTestJSON(t, w, map[string]any{
				"code": 99991672,
				"msg":  "Access denied. One of the following scopes is required: [contact:user.id:readonly].",
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL,
		Client:    srv.Client(),
	})

	_, err := svc.ResolveRecipient(context.Background(), "alice@example.com")
	if err == nil {
		t.Fatal("ResolveRecipient returned nil error")
	}
	if !strings.Contains(err.Error(), "status=400") ||
		!strings.Contains(err.Error(), "code=99991672") ||
		!strings.Contains(err.Error(), "contact:user.id:readonly") {
		t.Fatalf("error = %q, want status, code, and missing scope", err.Error())
	}
}

func TestLarkVerificationResolveMobileFallsBackToUserDetailEmail(t *testing.T) {
	var sawTokenAuth bool
	var sawDetail bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode token request: %v", err)
			}
			if body["app_id"] != "cli_test" || body["app_secret"] != "secret" {
				t.Fatalf("unexpected token body: %#v", body)
			}
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			if r.URL.Query().Get("user_id_type") != "open_id" {
				t.Fatalf("user_id_type = %q, want open_id", r.URL.Query().Get("user_id_type"))
			}
			if got := r.Header.Get("Authorization"); got != "Bearer tenant-token" {
				t.Fatalf("Authorization = %q, want bearer token", got)
			}
			sawTokenAuth = true
			var body struct {
				Emails  []string `json:"emails"`
				Mobiles []string `json:"mobiles"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode batch request: %v", err)
			}
			if len(body.Mobiles) != 1 || body.Mobiles[0] != "13800000000" {
				t.Fatalf("mobiles = %#v, want queried mobile", body.Mobiles)
			}
			if len(body.Emails) != 0 {
				t.Fatalf("emails = %#v, want none for mobile identifier", body.Emails)
			}
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice", "mobile": "13800000000"},
					},
				},
			})
		case "/open-apis/contact/v3/users/ou_alice":
			if r.URL.Query().Get("user_id_type") != "open_id" {
				t.Fatalf("detail user_id_type = %q, want open_id", r.URL.Query().Get("user_id_type"))
			}
			sawDetail = true
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user": map[string]any{
						"email": "Alice@Example.COM",
						"name":  "Alice",
					},
				},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL + "/open-apis/",
		Client:    srv.Client(),
	})

	recipient, err := svc.ResolveRecipient(context.Background(), " 13800000000 ")
	if err != nil {
		t.Fatalf("ResolveRecipient returned error: %v", err)
	}
	if !sawTokenAuth {
		t.Fatal("expected batch lookup to use tenant token")
	}
	if !sawDetail {
		t.Fatal("expected fallback user detail lookup")
	}
	if recipient.Email != "alice@example.com" {
		t.Fatalf("Email = %q, want normalized email", recipient.Email)
	}
	if recipient.OpenID != "ou_alice" {
		t.Fatalf("OpenID = %q, want ou_alice", recipient.OpenID)
	}
	if recipient.Destination != "Feishu/Lark" {
		t.Fatalf("Destination = %q, want masked destination", recipient.Destination)
	}
}

func TestLarkVerificationResolveMobileFallsBackToEnterpriseEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice", "mobile": "13800000000"},
					},
				},
			})
		case "/open-apis/contact/v3/users/ou_alice":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user": map[string]any{
						"enterprise_email": "Alice@Example.COM",
						"name":             "Alice",
					},
				},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL,
		Client:    srv.Client(),
	})

	recipient, err := svc.ResolveRecipient(context.Background(), "13800000000")
	if err != nil {
		t.Fatalf("ResolveRecipient returned error: %v", err)
	}
	if recipient.Email != "alice@example.com" {
		t.Fatalf("Email = %q, want normalized enterprise email", recipient.Email)
	}
}

func TestLarkVerificationResolveEmailUsesBatchEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			var body struct {
				Emails  []string `json:"emails"`
				Mobiles []string `json:"mobiles"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode batch request: %v", err)
			}
			if len(body.Emails) != 1 || body.Emails[0] != "alice@example.com" {
				t.Fatalf("emails = %#v, want normalized queried email", body.Emails)
			}
			if len(body.Mobiles) != 0 {
				t.Fatalf("mobiles = %#v, want none for email identifier", body.Mobiles)
			}
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice", "email": "Alice@Example.COM"},
					},
				},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL + "/open-apis",
		Client:    srv.Client(),
	})

	recipient, err := svc.ResolveRecipient(context.Background(), " Alice@Example.COM ")
	if err != nil {
		t.Fatalf("ResolveRecipient returned error: %v", err)
	}
	if recipient.Email != "alice@example.com" {
		t.Fatalf("Email = %q, want normalized email", recipient.Email)
	}
	if recipient.OpenID != "ou_alice" {
		t.Fatalf("OpenID = %q, want ou_alice", recipient.OpenID)
	}
}

func TestLarkVerificationResolveEmailUsesInputWhenBatchOmitsEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice"},
					},
				},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL,
		Client:    srv.Client(),
	})

	recipient, err := svc.ResolveRecipient(context.Background(), " Alice@Example.COM ")
	if err != nil {
		t.Fatalf("ResolveRecipient returned error: %v", err)
	}
	if recipient.Email != "alice@example.com" {
		t.Fatalf("Email = %q, want normalized input email", recipient.Email)
	}
	if recipient.OpenID != "ou_alice" {
		t.Fatalf("OpenID = %q, want ou_alice", recipient.OpenID)
	}
}

func TestLarkVerificationResolveRejectsUnavailableEmail(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice", "mobile": "13800000000"},
					},
				},
			})
		case "/open-apis/contact/v3/users/ou_alice":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{"user": map[string]any{}},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL,
		Client:    srv.Client(),
	})

	_, err := svc.ResolveRecipient(context.Background(), "13800000000")
	if err != ErrLarkRecipientEmailUnavailable {
		t.Fatalf("ResolveRecipient error = %v, want ErrLarkRecipientEmailUnavailable", err)
	}
}

func TestLarkVerificationSendMessagePostsTextPayload(t *testing.T) {
	var sawMessage bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/im/v1/messages":
			if r.URL.Query().Get("receive_id_type") != "open_id" {
				t.Fatalf("receive_id_type = %q, want open_id", r.URL.Query().Get("receive_id_type"))
			}
			if got := r.Header.Get("Authorization"); got != "Bearer tenant-token" {
				t.Fatalf("Authorization = %q, want bearer token", got)
			}
			var body struct {
				ReceiveID string `json:"receive_id"`
				MsgType   string `json:"msg_type"`
				Content   string `json:"content"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("decode message request: %v", err)
			}
			if body.ReceiveID != "ou_alice" {
				t.Fatalf("receive_id = %q, want ou_alice", body.ReceiveID)
			}
			if body.MsgType != "text" {
				t.Fatalf("msg_type = %q, want text", body.MsgType)
			}
			if !strings.Contains(body.Content, "654321") {
				t.Fatalf("content = %q, want verification code", body.Content)
			}
			var content map[string]string
			if err := json.Unmarshal([]byte(body.Content), &content); err != nil {
				t.Fatalf("content should be JSON string: %v", err)
			}
			if !strings.Contains(content["text"], "Multica") {
				t.Fatalf("content text = %q, want Multica copy", content["text"])
			}
			sawMessage = true
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{"message_id": "om_1"},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL + "/open-apis",
		Client:    srv.Client(),
	})

	err := svc.SendVerificationCode(context.Background(), LarkRecipient{
		Email:  "alice@example.com",
		OpenID: "ou_alice",
	}, "654321")
	if err != nil {
		t.Fatalf("SendVerificationCode returned error: %v", err)
	}
	if !sawMessage {
		t.Fatal("expected message endpoint to be called")
	}
}

func TestLarkVerificationTenantTokenCacheConcurrentAccess(t *testing.T) {
	var tokenRequests int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/open-apis/auth/v3/tenant_access_token/internal":
			atomic.AddInt64(&tokenRequests, 1)
			writeLarkTestJSON(t, w, map[string]any{
				"code":                0,
				"msg":                 "ok",
				"tenant_access_token": "tenant-token",
				"expire":              7200,
			})
		case "/open-apis/contact/v3/users/batch_get_id":
			writeLarkTestJSON(t, w, map[string]any{
				"code": 0,
				"msg":  "success",
				"data": map[string]any{
					"user_list": []map[string]any{
						{"user_id": "ou_alice", "email": "alice@example.com"},
					},
				},
			})
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	svc := NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   true,
		AppID:     "cli_test",
		AppSecret: "secret",
		BaseURL:   srv.URL + "/open-apis",
		Client:    srv.Client(),
	})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := svc.ResolveRecipient(context.Background(), "alice@example.com"); err != nil {
				t.Errorf("ResolveRecipient returned error: %v", err)
			}
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt64(&tokenRequests); got == 0 {
		t.Fatal("expected at least one tenant token request")
	}
}

func writeLarkTestJSON(t *testing.T, w http.ResponseWriter, v any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		t.Fatalf("write json: %v", err)
	}
}
