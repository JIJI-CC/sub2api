package service

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
)

var (
	ErrCapCaptchaVerificationFailed = infraerrors.BadRequest("CAP_CAPTCHA_VERIFICATION_FAILED", "cap captcha verification failed")
	ErrCapCaptchaNotConfigured      = infraerrors.ServiceUnavailable("CAP_CAPTCHA_NOT_CONFIGURED", "cap captcha not configured")
	ErrCapCaptchaInvalidConfig      = infraerrors.BadRequest("CAP_CAPTCHA_INVALID_CONFIG", "invalid cap captcha api endpoint or site key")
	ErrCapCaptchaInvalidSecretKey   = infraerrors.BadRequest("CAP_CAPTCHA_INVALID_SECRET_KEY", "invalid cap captcha secret key")
)

const (
	capCredentialValidationToken = "sub2api-credential-validation"
	// CapCaptchaVerifyEndpointEnv 可选的节点级后端 /siteverify 地址覆盖（例如 http://172.18.0.56:3000）。
	// 留空时默认复用数据库中的 cap_captcha_api_endpoint；配置后仅用于服务端校验，不下发给前端、不写数据库。
	CapCaptchaVerifyEndpointEnv = "CAP_CAPTCHA_VERIFY_ENDPOINT"
)

// CapCaptchaConfig contains the credentials required by Cap's self-hosted
// /siteverify endpoint. SecretKey must never be returned by a public handler.
type CapCaptchaConfig struct {
	Enabled     bool
	APIEndpoint string
	SiteKey     string
	SecretKey   string
}

// CapCaptchaVerifyResponse is the normalized HTTP response from Cap's /siteverify API.
type CapCaptchaVerifyResponse struct {
	StatusCode int
	Success    bool
	HasSuccess bool
	Error      string
}

// CapCaptchaVerifier calls the self-hosted Cap /siteverify endpoint.
type CapCaptchaVerifier interface {
	VerifyToken(ctx context.Context, verifyURL, secretKey, token string) (*CapCaptchaVerifyResponse, error)
}

// CapCaptchaService handles server-side verification for Cap (trycap.dev).
type CapCaptchaService struct {
	settingService *SettingService
	verifier       CapCaptchaVerifier
}

// NewCapCaptchaService creates a CapCaptchaService instance.
func NewCapCaptchaService(settingService *SettingService, verifier CapCaptchaVerifier) *CapCaptchaService {
	return &CapCaptchaService{
		settingService: settingService,
		verifier:       verifier,
	}
}

func isStrictRFC1123Hostname(host string) bool {
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			ch := label[i]
			isLower := ch >= 'a' && ch <= 'z'
			isDigit := ch >= '0' && ch <= '9'
			if !isLower && !isDigit && ch != '-' {
				return false
			}
		}
	}
	return true
}

// NormalizeCapCaptchaEndpoint validates and normalizes the self-hosted Cap base URL.
// Only public HTTPS endpoints with strict RFC 1123 hostnames or public IP literals,
// valid ports, and without credentials, backslashes, query (including bare '?'), or fragment are accepted.
func NormalizeCapCaptchaEndpoint(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.Contains(trimmed, "\\") {
		return "", ErrCapCaptchaInvalidConfig
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrCapCaptchaInvalidConfig
	}
	if !strings.EqualFold(parsed.Scheme, "https") || strings.TrimSpace(parsed.Host) == "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if strings.Contains(parsed.Host, "%") || strings.HasSuffix(parsed.Host, ":") {
		return "", ErrCapCaptchaInvalidConfig
	}

	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if net.ParseIP(host) == nil && !isStrictRFC1123Hostname(host) {
		return "", ErrCapCaptchaInvalidConfig
	}

	// Enforce public-only HTTPS host and valid port range [1, 65535].
	normalized, err := urlvalidator.ValidateHTTPSURL(trimmed, urlvalidator.ValidationOptions{
		AllowPrivate: false,
	})
	if err != nil {
		return "", ErrCapCaptchaInvalidConfig
	}
	return strings.TrimRight(normalized, "/"), nil
}

// ExtractCapCaptchaOrigin returns the normalized https://host[:port] origin for CSP injection.
func ExtractCapCaptchaOrigin(raw string) string {
	normalized, err := NormalizeCapCaptchaEndpoint(raw)
	if err != nil {
		return ""
	}
	parsed, err := url.Parse(normalized)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return "https://" + strings.ToLower(parsed.Host)
}

// ValidateCapCaptchaSiteKey validates a Cap site key so it can safely form a single path segment.
func ValidateCapCaptchaSiteKey(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", ErrCapCaptchaInvalidConfig
	}
	if strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "/\\?# \t\r\n") {
		return "", ErrCapCaptchaInvalidConfig
	}
	return trimmed, nil
}

// NormalizeCapCaptchaInternalVerifyEndpoint validates an operator-supplied backend-only
// Cap verify endpoint override (from CAP_CAPTCHA_VERIFY_ENDPOINT).
// Unlike NormalizeCapCaptchaEndpoint, it permits http:// and private/loopback hosts for
// same-host or VPC deployments while still rejecting credentials, query, fragment, and invalid ports.
func NormalizeCapCaptchaInternalVerifyEndpoint(raw string) (string, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || strings.Contains(trimmed, "\\") {
		return "", ErrCapCaptchaInvalidConfig
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", ErrCapCaptchaInvalidConfig
	}
	if (!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) || strings.TrimSpace(parsed.Host) == "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if strings.Contains(parsed.Host, "%") || strings.HasSuffix(parsed.Host, ":") {
		return "", ErrCapCaptchaInvalidConfig
	}

	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	if host == "" {
		return "", ErrCapCaptchaInvalidConfig
	}
	if net.ParseIP(host) == nil && !isStrictRFC1123Hostname(host) {
		return "", ErrCapCaptchaInvalidConfig
	}

	normalized, err := urlvalidator.ValidateHTTPURL(trimmed, true, urlvalidator.ValidationOptions{
		AllowPrivate: true,
	})
	if err != nil {
		return "", ErrCapCaptchaInvalidConfig
	}
	return strings.TrimRight(normalized, "/"), nil
}

// ResolveCapCaptchaVerifyEndpointOverride reads and validates CAP_CAPTCHA_VERIFY_ENDPOINT.
// Returns ("", false, nil) when unset so callers fall back to the public cap_captcha_api_endpoint.
func ResolveCapCaptchaVerifyEndpointOverride() (string, bool, error) {
	raw := strings.TrimSpace(os.Getenv(CapCaptchaVerifyEndpointEnv))
	if raw == "" {
		return "", false, nil
	}
	normalized, err := NormalizeCapCaptchaInternalVerifyEndpoint(raw)
	if err != nil {
		return "", true, err
	}
	return normalized, true, nil
}

// BuildCapCaptchaVerifyURL builds <endpoint>/<siteKey>/siteverify.
func BuildCapCaptchaVerifyURL(apiEndpoint, siteKey string) (string, error) {
	normalizedEndpoint, err := NormalizeCapCaptchaEndpoint(apiEndpoint)
	if err != nil {
		return "", err
	}
	normalizedSiteKey, err := ValidateCapCaptchaSiteKey(siteKey)
	if err != nil {
		return "", err
	}
	return normalizedEndpoint + "/" + url.PathEscape(normalizedSiteKey) + "/siteverify", nil
}

func resolveCapCaptchaVerifyURL(apiEndpoint, siteKey string) (string, error) {
	publicVerifyURL, err := BuildCapCaptchaVerifyURL(apiEndpoint, siteKey)
	if err != nil {
		return "", err
	}
	overrideEndpoint, hasOverride, err := ResolveCapCaptchaVerifyEndpointOverride()
	if err != nil {
		logger.LegacyPrintf("service.cap_captcha", "%s", "[CapCaptcha] invalid CAP_CAPTCHA_VERIFY_ENDPOINT override")
		return "", err
	}
	if !hasOverride {
		return publicVerifyURL, nil
	}
	normalizedSiteKey, err := ValidateCapCaptchaSiteKey(siteKey)
	if err != nil {
		return "", err
	}
	return overrideEndpoint + "/" + url.PathEscape(normalizedSiteKey) + "/siteverify", nil
}

// VerifyTokenWithConfig verifies a Cap widget token against the configured instance.
// Network or verifier errors fail closed to prevent bypassing captcha protection.
func (s *CapCaptchaService) VerifyTokenWithConfig(ctx context.Context, config CapCaptchaConfig, token string) error {
	if s == nil || s.verifier == nil {
		return ErrCapCaptchaNotConfigured
	}
	verifyURL, err := resolveCapCaptchaVerifyURL(config.APIEndpoint, config.SiteKey)
	if err != nil || strings.TrimSpace(config.SecretKey) == "" {
		logger.LegacyPrintf("service.cap_captcha", "%s", "[CapCaptcha] configuration incomplete or invalid")
		return ErrCapCaptchaNotConfigured
	}

	trimmedToken := strings.TrimSpace(token)
	if trimmedToken == "" {
		logger.LegacyPrintf("service.cap_captcha", "%s", "[CapCaptcha] token is empty")
		return ErrCapCaptchaVerificationFailed
	}

	result, err := s.verifier.VerifyToken(ctx, verifyURL, strings.TrimSpace(config.SecretKey), trimmedToken)
	if err != nil {
		logger.LegacyPrintf("service.cap_captcha", "[CapCaptcha] verify request failed: %v", err)
		return fmt.Errorf("%w: verifier request failed", ErrCapCaptchaVerificationFailed)
	}

	if result == nil || result.StatusCode < 200 || result.StatusCode >= 300 || !result.Success {
		// 仅记录状态码，不打印上游原始错误文本，避免第三方服务在异常响应中回显密钥。
		if result != nil {
			logger.LegacyPrintf("service.cap_captcha", "[CapCaptcha] rejected, status=%d", result.StatusCode)
		}
		return ErrCapCaptchaVerificationFailed
	}

	return nil
}

func isCapTokenNotFoundError(lowerErr string) bool {
	return lowerErr == "token not found" || lowerErr == "token_not_found"
}

// ValidateCredentials probes the configured Cap /siteverify endpoint with a dummy token
// when saving admin settings to catch unreachable URLs, wrong site keys, invalid secrets,
// or non-Cap servers that blindly accept arbitrary tokens.
func (s *CapCaptchaService) ValidateCredentials(ctx context.Context, apiEndpoint, siteKey, secretKey string) error {
	if s == nil || s.verifier == nil {
		return ErrCapCaptchaNotConfigured
	}
	verifyURL, err := resolveCapCaptchaVerifyURL(apiEndpoint, siteKey)
	if err != nil {
		return err
	}
	trimmedSecret := strings.TrimSpace(secretKey)
	if trimmedSecret == "" {
		return ErrCapCaptchaInvalidSecretKey
	}

	result, err := s.verifier.VerifyToken(ctx, verifyURL, trimmedSecret, capCredentialValidationToken)
	if err != nil {
		return fmt.Errorf("validate cap captcha credentials: %w", err)
	}
	if result == nil {
		return ErrCapCaptchaInvalidConfig
	}

	lowerErr := strings.ToLower(strings.TrimSpace(result.Error))

	switch result.StatusCode {
	case 401, 403:
		return ErrCapCaptchaInvalidSecretKey
	case 404:
		// 真实 Cap (capd / Standalone) 在 site_key 和 secret 通过鉴权后，
		// 对未签发/不存在的探测令牌可能返回 404 {"success":false,"error":"Token not found"}。
		if !result.Success && isCapTokenNotFoundError(lowerErr) {
			return nil
		}
		return ErrCapCaptchaInvalidConfig
	case 200, 400:
		// 假探测令牌绝对不能被判为成功，否则说明目标并非正常的 Cap /siteverify 端点。
		if result.Success {
			return ErrCapCaptchaInvalidConfig
		}
		if strings.Contains(lowerErr, "secret") || strings.Contains(lowerErr, "unauthorized") || strings.Contains(lowerErr, "forbidden") {
			return ErrCapCaptchaInvalidSecretKey
		}
		if isCapTokenNotFoundError(lowerErr) {
			return nil
		}
		if strings.Contains(lowerErr, "site key") || strings.Contains(lowerErr, "sitekey") || strings.Contains(lowerErr, "not found") {
			return ErrCapCaptchaInvalidConfig
		}
		// 明确返回 success: false，或在 400 中返回明确的 token/solution/response 校验错误。
		if result.HasSuccess {
			return nil
		}
		if result.StatusCode == 400 && (strings.Contains(lowerErr, "token") || strings.Contains(lowerErr, "solution") || strings.Contains(lowerErr, "response")) {
			return nil
		}
		return ErrCapCaptchaInvalidConfig
	default:
		if result.StatusCode >= 500 {
			return fmt.Errorf("cap captcha server returned status %d", result.StatusCode)
		}
		return ErrCapCaptchaInvalidConfig
	}
}
