package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const defaultLarkOpenAPIBaseURL = "https://open.feishu.cn/open-apis"

var (
	ErrLarkVerificationNotConfigured = errors.New("lark verification is not configured")
	ErrLarkRecipientNotFound         = errors.New("lark recipient not found")
	ErrLarkRecipientEmailUnavailable = errors.New("lark recipient email unavailable")
)

type LarkVerificationConfig struct {
	Enabled   bool
	AppID     string
	AppSecret string
	BaseURL   string
	Client    *http.Client
}

type LarkRecipient struct {
	Email       string
	OpenID      string
	Destination string
}

type LarkVerificationService struct {
	enabled   bool
	appID     string
	appSecret string
	baseURL   string
	client    *http.Client

	tokenMu        sync.Mutex
	token          string
	tokenExpiresAt time.Time
}

func LarkVerificationConfiguredFromEnv() bool {
	return larkVerificationEnabled(os.Getenv("LARK_VERIFICATION_ENABLED")) &&
		strings.TrimSpace(os.Getenv("LARK_APP_ID")) != "" &&
		strings.TrimSpace(os.Getenv("LARK_APP_SECRET")) != ""
}

func NewLarkVerificationServiceFromEnv() *LarkVerificationService {
	return NewLarkVerificationService(LarkVerificationConfig{
		Enabled:   larkVerificationEnabled(os.Getenv("LARK_VERIFICATION_ENABLED")),
		AppID:     os.Getenv("LARK_APP_ID"),
		AppSecret: os.Getenv("LARK_APP_SECRET"),
		BaseURL:   os.Getenv("LARK_OPENAPI_BASE_URL"),
	})
}

func NewLarkVerificationService(cfg LarkVerificationConfig) *LarkVerificationService {
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &LarkVerificationService{
		enabled:   cfg.Enabled,
		appID:     strings.TrimSpace(cfg.AppID),
		appSecret: strings.TrimSpace(cfg.AppSecret),
		baseURL:   normalizeLarkOpenAPIBaseURL(cfg.BaseURL),
		client:    client,
	}
}

func (s *LarkVerificationService) Configured() bool {
	return s != nil && s.enabled && s.appID != "" && s.appSecret != ""
}

func (s *LarkVerificationService) ResolveRecipient(ctx context.Context, identifier string) (LarkRecipient, error) {
	if !s.Configured() {
		return LarkRecipient{}, ErrLarkVerificationNotConfigured
	}

	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return LarkRecipient{}, ErrLarkRecipientNotFound
	}

	token, err := s.tenantAccessToken(ctx)
	if err != nil {
		return LarkRecipient{}, err
	}

	payload := larkBatchGetIDRequest{}
	queriedEmail := ""
	if strings.Contains(identifier, "@") {
		queriedEmail = strings.ToLower(identifier)
		payload.Emails = []string{queriedEmail}
	} else {
		payload.Mobiles = []string{identifier}
	}

	var resp larkBatchGetIDResponse
	if err := s.doJSON(ctx, http.MethodPost, s.baseURL+"/contact/v3/users/batch_get_id?user_id_type=open_id", token, payload, &resp); err != nil {
		return LarkRecipient{}, err
	}
	if resp.Code != 0 {
		return LarkRecipient{}, fmt.Errorf("lark batch_get_id failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	if len(resp.Data.UserList) == 0 || strings.TrimSpace(resp.Data.UserList[0].UserID) == "" {
		return LarkRecipient{}, ErrLarkRecipientNotFound
	}

	user := resp.Data.UserList[0]
	openID := strings.TrimSpace(user.UserID)
	email := strings.ToLower(strings.TrimSpace(user.Email))
	if email == "" && queriedEmail != "" {
		email = queriedEmail
	}
	if email == "" {
		email, err = s.userEmail(ctx, token, openID)
		if err != nil {
			return LarkRecipient{}, err
		}
	}
	if email == "" {
		return LarkRecipient{}, ErrLarkRecipientEmailUnavailable
	}

	return LarkRecipient{
		Email:       email,
		OpenID:      openID,
		Destination: "Feishu/Lark",
	}, nil
}

func (s *LarkVerificationService) SendVerificationCode(ctx context.Context, recipient LarkRecipient, code string) error {
	if !s.Configured() {
		return ErrLarkVerificationNotConfigured
	}
	openID := strings.TrimSpace(recipient.OpenID)
	if openID == "" {
		return ErrLarkRecipientNotFound
	}

	token, err := s.tenantAccessToken(ctx)
	if err != nil {
		return err
	}

	content, err := json.Marshal(map[string]string{
		"text": fmt.Sprintf("Your Multica verification code is %s. It expires in 10 minutes.", code),
	})
	if err != nil {
		return err
	}

	var resp larkAPIResponse
	err = s.doJSON(ctx, http.MethodPost, s.baseURL+"/im/v1/messages?receive_id_type=open_id", token, map[string]string{
		"receive_id": openID,
		"msg_type":   "text",
		"content":    string(content),
	}, &resp)
	if err != nil {
		return err
	}
	if resp.Code != 0 {
		return fmt.Errorf("lark send message failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	return nil
}

func (s *LarkVerificationService) userEmail(ctx context.Context, token, openID string) (string, error) {
	var resp larkUserDetailResponse
	endpoint := s.baseURL + "/contact/v3/users/" + url.PathEscape(openID) + "?user_id_type=open_id"
	if err := s.doJSON(ctx, http.MethodGet, endpoint, token, nil, &resp); err != nil {
		return "", err
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("lark user detail failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	email := strings.ToLower(strings.TrimSpace(resp.Data.User.Email))
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(resp.Data.User.EnterpriseEmail))
	}
	if email == "" {
		email = strings.ToLower(strings.TrimSpace(resp.Data.Email))
	}
	if email == "" {
		return "", ErrLarkRecipientEmailUnavailable
	}
	return email, nil
}

func (s *LarkVerificationService) tenantAccessToken(ctx context.Context) (string, error) {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()

	if !s.tokenExpiresAt.IsZero() && s.token != "" && time.Now().Before(s.tokenExpiresAt) {
		return s.token, nil
	}

	var resp larkTenantTokenResponse
	err := s.doJSON(ctx, http.MethodPost, s.baseURL+"/auth/v3/tenant_access_token/internal", "", map[string]string{
		"app_id":     s.appID,
		"app_secret": s.appSecret,
	}, &resp)
	if err != nil {
		return "", err
	}
	if resp.Code != 0 {
		return "", fmt.Errorf("lark tenant token failed: code=%d msg=%s", resp.Code, resp.Msg)
	}
	token := strings.TrimSpace(resp.TenantAccessToken)
	if token == "" {
		return "", fmt.Errorf("lark tenant token response missing token")
	}

	expiresIn := resp.Expire
	if expiresIn <= 0 {
		expiresIn = 7200
	}
	refreshAfter := expiresIn - 300
	if refreshAfter <= 0 {
		refreshAfter = expiresIn
	}
	s.token = token
	s.tokenExpiresAt = time.Now().Add(time.Duration(refreshAfter) * time.Second)
	return token, nil
}

func (s *LarkVerificationService) doJSON(ctx context.Context, method, endpoint, bearer string, payload any, out any) error {
	var body *bytes.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	} else {
		body = bytes.NewReader(nil)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	res, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return larkHTTPStatusError(res)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func larkHTTPStatusError(res *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil {
		return fmt.Errorf("lark api returned status=%d; failed to read error body: %w", res.StatusCode, err)
	}

	var apiErr larkAPIResponse
	if err := json.Unmarshal(body, &apiErr); err == nil && (apiErr.Code != 0 || apiErr.Msg != "") {
		return fmt.Errorf("lark api returned status=%d code=%d msg=%s", res.StatusCode, apiErr.Code, apiErr.Msg)
	}
	if len(body) == 0 {
		return fmt.Errorf("lark api returned status=%d", res.StatusCode)
	}
	return fmt.Errorf("lark api returned status=%d body=%s", res.StatusCode, strings.TrimSpace(string(body)))
}

func normalizeLarkOpenAPIBaseURL(raw string) string {
	base := strings.TrimSpace(raw)
	if base == "" {
		base = defaultLarkOpenAPIBaseURL
	}
	base = strings.TrimRight(base, "/")
	if strings.HasSuffix(base, "/open-apis") {
		return base
	}
	return base + "/open-apis"
}

func larkVerificationEnabled(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}

type larkAPIResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
}

type larkTenantTokenResponse struct {
	Code              int    `json:"code"`
	Msg               string `json:"msg"`
	TenantAccessToken string `json:"tenant_access_token"`
	Expire            int    `json:"expire"`
}

type larkBatchGetIDRequest struct {
	Emails  []string `json:"emails,omitempty"`
	Mobiles []string `json:"mobiles,omitempty"`
}

type larkBatchGetIDResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		UserList []struct {
			UserID string `json:"user_id"`
			Email  string `json:"email"`
			Mobile string `json:"mobile"`
		} `json:"user_list"`
	} `json:"data"`
}

type larkUserDetailResponse struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data struct {
		Email string `json:"email"`
		User  struct {
			Email           string `json:"email"`
			EnterpriseEmail string `json:"enterprise_email"`
		} `json:"user"`
	} `json:"data"`
}
