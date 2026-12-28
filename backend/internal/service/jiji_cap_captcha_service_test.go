//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type capVerifierSpy struct {
	called        int
	lastVerifyURL string
	lastSecretKey string
	lastToken     string
	result        *CapCaptchaVerifyResponse
	err           error
}

func (s *capVerifierSpy) VerifyToken(_ context.Context, verifyURL, secretKey, token string) (*CapCaptchaVerifyResponse, error) {
	s.called++
	s.lastVerifyURL = verifyURL
	s.lastSecretKey = secretKey
	s.lastToken = token
	if s.err != nil {
		return nil, s.err
	}
	if s.result != nil {
		return s.result, nil
	}
	return &CapCaptchaVerifyResponse{StatusCode: 200, HasSuccess: true, Success: true}, nil
}

func capTestConfig() CapCaptchaConfig {
	return CapCaptchaConfig{
		Enabled:     true,
		APIEndpoint: "https://cap.example.com/",
		SiteKey:     "site-key-1",
		SecretKey:   "cap-secret-1",
	}
}

func capEnabledSettings() map[string]string {
	return map[string]string{
		SettingKeyCapCaptchaEnabled:     "true",
		SettingKeyCapCaptchaAPIEndpoint: "https://cap.example.com/",
		SettingKeyCapCaptchaSiteKey:     "site-key-1",
		SettingKeyCapCaptchaSecretKey:   "cap-secret-1",
	}
}

func newCapAuthServiceForTest(cfg *config.Config, settings map[string]string, capSpy *capVerifierSpy) *AuthService {
	settingService := NewSettingService(&settingPublicRepoStub{values: settings}, cfg)
	authService := NewAuthService(
		nil,
		nil,
		nil,
		nil,
		cfg,
		settingService,
		nil,
		NewTurnstileService(settingService, &turnstileVerifierSpy{}),
		nil,
		nil,
		nil,
		nil,
		nil,
	)
	authService.SetCapCaptchaService(NewCapCaptchaService(settingService, capSpy))
	return authService
}

func TestCapEndpointAndSiteKeyNormalization(t *testing.T) {
	endpoint, err := NormalizeCapCaptchaEndpoint("  https://cap.example.com/sub/// ")
	require.NoError(t, err)
	require.Equal(t, "https://cap.example.com/sub", endpoint)
	require.Equal(t, "https://cap.example.com", ExtractCapCaptchaOrigin(endpoint))

	_, err = NormalizeCapCaptchaEndpoint("http://cap.example.com")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	_, err = NormalizeCapCaptchaEndpoint("https://cap.example.com?foo=bar")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	_, err = NormalizeCapCaptchaEndpoint("https://cap.example.com?")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	_, err = NormalizeCapCaptchaEndpoint("https://user:pass@cap.example.com")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	for _, badEndpoint := range []string{
		"https://*.example.com",
		"https://cap.example.com;sandbox",
		"https://cap.example.com'evil'",
		"https://localhost",
		"https://127.0.0.1",
		"https://10.0.0.1",
		"https://[::1]",
		"https://:443",
		"https://cap.example.com:99999",
		"https://cap.example.com:0",
		"https://cap.example.com\\path",
		"https://[2001:db8::1%25eth0]",
	} {
		_, err = NormalizeCapCaptchaEndpoint(badEndpoint)
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig, "endpoint should be rejected: %s", badEndpoint)
	}

	_, err = ValidateCapCaptchaSiteKey(".")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	_, err = ValidateCapCaptchaSiteKey("../admin")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	_, err = ValidateCapCaptchaSiteKey("site/key")
	require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)

	verifyURL, err := BuildCapCaptchaVerifyURL("https://cap.example.com/", "site-key-1")
	require.NoError(t, err)
	require.Equal(t, "https://cap.example.com/site-key-1/siteverify", verifyURL)
}

func TestCapCaptchaServiceVerifyToken(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "valid-cap-token")
		require.NoError(t, err)
		require.Equal(t, 1, spy.called)
		require.Equal(t, "https://cap.example.com/site-key-1/siteverify", spy.lastVerifyURL)
		require.Equal(t, "cap-secret-1", spy.lastSecretKey)
		require.Equal(t, "valid-cap-token", spy.lastToken)
	})

	t.Run("empty_token_rejected_without_network", func(t *testing.T) {
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "  ")
		require.ErrorIs(t, err, ErrCapCaptchaVerificationFailed)
		require.Equal(t, 0, spy.called)
	})

	t.Run("fails_closed_on_network_error", func(t *testing.T) {
		spy := &capVerifierSpy{err: errors.New("timeout")}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "valid-cap-token")
		require.ErrorIs(t, err, ErrCapCaptchaVerificationFailed)
	})

	t.Run("rejects_false_result", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 200, HasSuccess: true, Success: false, Error: "Invalid token"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "bad-token")
		require.ErrorIs(t, err, ErrCapCaptchaVerificationFailed)
	})

	t.Run("uses_internal_verify_endpoint_env_override_without_exposing_to_public_settings", func(t *testing.T) {
		t.Setenv(CapCaptchaVerifyEndpointEnv, "http://172.18.0.56:3000/")
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "valid-cap-token")
		require.NoError(t, err)
		require.Equal(t, 1, spy.called)
		require.Equal(t, "http://172.18.0.56:3000/site-key-1/siteverify", spy.lastVerifyURL)

		// 确认对外公开配置仍返回公网 cap_captcha_api_endpoint，不泄露内网地址。
		settingService := NewSettingService(&settingPublicRepoStub{values: capEnabledSettings()}, &config.Config{})
		pub, err := settingService.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, "https://cap.example.com", pub.CapCaptchaAPIEndpoint)
	})

	t.Run("fails_closed_on_invalid_internal_verify_endpoint_env", func(t *testing.T) {
		t.Setenv(CapCaptchaVerifyEndpointEnv, "http://user:pass@172.18.0.56:3000")
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.VerifyTokenWithConfig(context.Background(), capTestConfig(), "valid-cap-token")
		require.ErrorIs(t, err, ErrCapCaptchaNotConfigured)
		require.Equal(t, 0, spy.called)
	})

	t.Run("rejects_incomplete_config", func(t *testing.T) {
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)
		cfg := capTestConfig()
		cfg.SecretKey = ""

		err := svc.VerifyTokenWithConfig(context.Background(), cfg, "valid-cap-token")
		require.ErrorIs(t, err, ErrCapCaptchaNotConfigured)
	})
}

func TestCapCaptchaServiceValidateCredentials(t *testing.T) {
	t.Run("accepts_200_success_false_for_dummy_token", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 200, HasSuccess: true, Success: false}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.NoError(t, err)
	})

	t.Run("rejects_200_success_true_for_dummy_token", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 200, HasSuccess: true, Success: true}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)
	})

	t.Run("accepts_400_invalid_solution", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 400, Error: "Invalid solution"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.NoError(t, err)
	})

	t.Run("rejects_400_unrelated_error_message", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 400, Error: "Malformed JSON body"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)
	})

	t.Run("rejects_403_invalid_secret", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 403, Error: "Invalid secret"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "bad-secret")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidSecretKey)
	})

	t.Run("rejects_400_invalid_secret_message", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 400, Error: "Invalid secret key"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "bad-secret")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidSecretKey)
	})

	t.Run("accepts_404_token_not_found_from_real_cap_server", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 404, HasSuccess: true, Success: false, Error: "Token not found"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.NoError(t, err)
	})

	t.Run("accepts_400_token_not_found", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 400, HasSuccess: true, Success: false, Error: "Token not found"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.NoError(t, err)
	})

	t.Run("rejects_404_site_key_not_found", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 404, Error: "Not Found"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "missing", "secret-1")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)
	})

	t.Run("uses_internal_verify_endpoint_env_override", func(t *testing.T) {
		t.Setenv(CapCaptchaVerifyEndpointEnv, "http://172.18.0.56:3000")
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 404, HasSuccess: true, Success: false, Error: "Token not found"}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.NoError(t, err)
		require.Equal(t, "http://172.18.0.56:3000/site-1/siteverify", spy.lastVerifyURL)
	})

	t.Run("rejects_invalid_public_endpoint_even_with_internal_override", func(t *testing.T) {
		t.Setenv(CapCaptchaVerifyEndpointEnv, "http://172.18.0.56:3000")
		spy := &capVerifierSpy{}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "http://172.18.0.56:3000", "site-1", "secret-1")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)
		require.Equal(t, 0, spy.called)
	})

	t.Run("rejects_unrelated_empty_json_object", func(t *testing.T) {
		spy := &capVerifierSpy{result: &CapCaptchaVerifyResponse{StatusCode: 200}}
		svc := NewCapCaptchaService(nil, spy)

		err := svc.ValidateCredentials(context.Background(), "https://cap.example.com", "site-1", "secret-1")
		require.ErrorIs(t, err, ErrCapCaptchaInvalidConfig)
	})
}

func TestAuthServiceVerifyCaptchaDispatchesCap(t *testing.T) {
	spy := &capVerifierSpy{}
	authService := newCapAuthServiceForTest(&config.Config{}, capEnabledSettings(), spy)

	err := authService.VerifyCaptcha(context.Background(), CaptchaProof{TurnstileToken: "cap-token-1"}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, 1, spy.called)
	require.Equal(t, "cap-token-1", spy.lastToken)
}

func TestAuthServiceVerifyCaptchaRejectsCapConflict(t *testing.T) {
	settings := capEnabledSettings()
	settings[SettingKeyTurnstileEnabled] = "true"
	settings[SettingKeyTurnstileSecretKey] = "ts-secret"
	authService := newCapAuthServiceForTest(&config.Config{}, settings, &capVerifierSpy{})

	err := authService.VerifyCaptcha(context.Background(), CaptchaProof{TurnstileToken: "cap-token-1"}, "127.0.0.1")
	require.ErrorIs(t, err, ErrCaptchaProviderConflict)
}

func TestAuthServiceVerifyActionCaptchaSkipsWhenOnlyCapEnabled(t *testing.T) {
	spy := &capVerifierSpy{}
	authService := newCapAuthServiceForTest(&config.Config{}, capEnabledSettings(), spy)

	// Cap aligns with Turnstile scope and does not gate OAuth start / passkey action endpoints.
	err := authService.VerifyActionCaptchaIfEnabled(context.Background(), CaptchaProof{}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, 0, spy.called)
}

func TestSettingServiceGetCapCaptchaOriginAndPublicFiltering(t *testing.T) {
	t.Run("returns_origin_when_enabled", func(t *testing.T) {
		settingService := NewSettingService(&settingPublicRepoStub{values: capEnabledSettings()}, &config.Config{})
		origin, err := settingService.GetCapCaptchaOrigin(context.Background())
		require.NoError(t, err)
		require.Equal(t, "https://cap.example.com", origin)

		pub, err := settingService.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.True(t, pub.CapCaptchaEnabled)
		require.Equal(t, "https://cap.example.com", pub.CapCaptchaAPIEndpoint)
		require.Equal(t, "site-key-1", pub.CapCaptchaSiteKey)
	})

	t.Run("hides_endpoint_and_site_key_when_disabled_or_dirty", func(t *testing.T) {
		values := map[string]string{
			SettingKeyCapCaptchaEnabled:     "false",
			SettingKeyCapCaptchaAPIEndpoint: "https://user:pass@cap.example.com",
			SettingKeyCapCaptchaSiteKey:     "site-key-1",
		}
		settingService := NewSettingService(&settingPublicRepoStub{values: values}, &config.Config{})
		origin, err := settingService.GetCapCaptchaOrigin(context.Background())
		require.NoError(t, err)
		require.Empty(t, origin)

		pub, err := settingService.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.False(t, pub.CapCaptchaEnabled)
		require.Empty(t, pub.CapCaptchaAPIEndpoint)
		require.Empty(t, pub.CapCaptchaSiteKey)
	})
}
