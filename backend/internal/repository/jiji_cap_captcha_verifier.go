package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

const capCaptchaMaxResponseBytes = 64 * 1024

type capCaptchaVerifier struct {
	httpClient         *http.Client
	internalHTTPClient *http.Client
	initErr            error
}

type capSiteVerifyRequest struct {
	Secret   string `json:"secret"`
	Response string `json:"response"`
}

type capSiteVerifyPayload struct {
	Success *bool  `json:"success"`
	Error   string `json:"error"`
}

// NewCapCaptchaVerifier creates a Cap /siteverify verifier with SSRF IP validation enabled.
// If the validated HTTP client cannot be constructed, initErr is retained so VerifyToken fails closed
// instead of silently falling back to an unvalidated http.Client.
// A separate internalHTTPClient (with AllowPrivateHosts) is used exclusively when verifyURL
// matches the operator-configured CAP_CAPTCHA_VERIFY_ENDPOINT environment override.
func NewCapCaptchaVerifier() service.CapCaptchaVerifier {
	sharedClient, err := httpclient.GetClient(httpclient.Options{
		Timeout:            10 * time.Second,
		ValidateResolvedIP: true,
	})
	if err != nil {
		return &capCaptchaVerifier{initErr: fmt.Errorf("init validated http client: %w", err)}
	}
	internalClient, err := httpclient.GetClient(httpclient.Options{
		Timeout:            10 * time.Second,
		ValidateResolvedIP: true,
		AllowPrivateHosts:  true,
	})
	if err != nil {
		return &capCaptchaVerifier{initErr: fmt.Errorf("init internal http client: %w", err)}
	}
	return &capCaptchaVerifier{
		httpClient:         sharedClient,
		internalHTTPClient: internalClient,
	}
}

func isTrustedInternalCapVerifyURL(verifyURL string) bool {
	overrideEndpoint, hasOverride, err := service.ResolveCapCaptchaVerifyEndpointOverride()
	if err != nil || !hasOverride {
		return false
	}
	if verifyURL != overrideEndpoint && !strings.HasPrefix(verifyURL, overrideEndpoint+"/") {
		return false
	}
	parsedVerify, err := url.Parse(verifyURL)
	if err != nil {
		return false
	}
	parsedOverride, err := url.Parse(overrideEndpoint)
	if err != nil {
		return false
	}
	return strings.EqualFold(parsedVerify.Scheme, parsedOverride.Scheme) &&
		strings.EqualFold(parsedVerify.Host, parsedOverride.Host)
}

func (v *capCaptchaVerifier) VerifyToken(ctx context.Context, verifyURL, secretKey, token string) (*service.CapCaptchaVerifyResponse, error) {
	if v == nil || v.initErr != nil {
		if v != nil && v.initErr != nil {
			return nil, v.initErr
		}
		return nil, fmt.Errorf("cap captcha verifier not initialized")
	}
	if v.httpClient == nil {
		return nil, fmt.Errorf("cap captcha http client not initialized")
	}

	bodyBytes, err := json.Marshal(capSiteVerifyRequest{
		Secret:   secretKey,
		Response: token,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, verifyURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	// 浅拷贝共享 client 并禁用 3xx 重定向，防止 307/308 把 secret 转发到跨源或明文 HTTP，
	// 也防止 301/302/303 将 POST 降级为 GET。
	baseClient := v.httpClient
	if v.internalHTTPClient != nil && isTrustedInternalCapVerifyURL(verifyURL) {
		baseClient = v.internalHTTPClient
	}
	client := *baseClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, fmt.Errorf("unexpected redirect status %d", resp.StatusCode)
	}

	// Read one byte past the limit so oversized responses are explicitly rejected
	// instead of silently truncated into potentially valid JSON.
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, capCaptchaMaxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if len(rawBody) > capCaptchaMaxResponseBytes {
		return nil, fmt.Errorf("response body exceeds limit (%d bytes)", capCaptchaMaxResponseBytes)
	}

	result := &service.CapCaptchaVerifyResponse{
		StatusCode: resp.StatusCode,
	}

	trimmed := bytes.TrimSpace(rawBody)
	if len(trimmed) == 0 {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
			return result, nil
		}
		return nil, fmt.Errorf("empty response (status %d)", resp.StatusCode)
	}

	var payload capSiteVerifyPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound {
			return result, nil
		}
		return nil, fmt.Errorf("decode response (status %d): %w", resp.StatusCode, err)
	}

	if payload.Success != nil {
		result.HasSuccess = true
		result.Success = *payload.Success
	}
	result.Error = strings.TrimSpace(payload.Error)

	return result, nil
}
