//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestCapCaptchaVerifier_VerifySuccess(t *testing.T) {
	var receivedMethod string
	var receivedPath string
	var receivedContentType string
	var receivedBody map[string]string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedPath = r.URL.Path
		receivedContentType = r.Header.Get("Content-Type")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&receivedBody))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	verifier := &capCaptchaVerifier{httpClient: srv.Client()}
	res, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "cap-token-abc")

	require.NoError(t, err)
	require.Equal(t, http.MethodPost, receivedMethod)
	require.Equal(t, "/site-123/siteverify", receivedPath)
	require.Equal(t, "application/json", receivedContentType)
	require.Equal(t, "secret-xyz", receivedBody["secret"])
	require.Equal(t, "cap-token-abc", receivedBody["response"])
	require.Equal(t, http.StatusOK, res.StatusCode)
	require.True(t, res.HasSuccess)
	require.True(t, res.Success)
	require.Empty(t, res.Error)
}

func TestCapCaptchaVerifier_VerifyFalseAndErrorPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"success":false,"error":"Invalid solution"}`))
	}))
	defer srv.Close()

	verifier := &capCaptchaVerifier{httpClient: srv.Client()}
	res, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "bad-token")

	require.NoError(t, err)
	require.Equal(t, http.StatusBadRequest, res.StatusCode)
	require.True(t, res.HasSuccess)
	require.False(t, res.Success)
	require.Equal(t, "Invalid solution", res.Error)
}

func TestCapCaptchaVerifier_RejectsNonJSON200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<html><body>not cap</body></html>`))
	}))
	defer srv.Close()

	verifier := &capCaptchaVerifier{httpClient: srv.Client()}
	_, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "token")

	require.Error(t, err)
}

func TestCapCaptchaVerifier_RejectsOversizedResponse(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true}` + strings.Repeat(" ", capCaptchaMaxResponseBytes)))
	}))
	defer srv.Close()

	verifier := &capCaptchaVerifier{httpClient: srv.Client()}
	_, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "token")

	require.Error(t, err)
	require.Contains(t, err.Error(), "exceeds limit")
}

func TestCapCaptchaVerifier_FailsClosedOnInitError(t *testing.T) {
	initErr := errors.New("validated client failed")
	verifier := &capCaptchaVerifier{initErr: initErr}
	_, err := verifier.VerifyToken(context.Background(), "https://cap.example.com/site-1/siteverify", "secret", "token")
	require.ErrorIs(t, err, initErr)
}

func TestCapCaptchaVerifier_RejectsRedirects(t *testing.T) {
	targetCalled := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetCalled = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	verifier := &capCaptchaVerifier{httpClient: redirector.Client()}
	_, err := verifier.VerifyToken(context.Background(), redirector.URL+"/site-1/siteverify", "secret-xyz", "token")

	require.Error(t, err)
	require.Contains(t, err.Error(), "redirect")
	require.False(t, targetCalled, "secret must never be forwarded to a redirect target")
}

func TestCapCaptchaVerifier_PreservesAuthStatusWithoutJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("Forbidden"))
	}))
	defer srv.Close()

	verifier := &capCaptchaVerifier{httpClient: srv.Client()}
	res, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "bad-secret", "token")

	require.NoError(t, err)
	require.Equal(t, http.StatusForbidden, res.StatusCode)
	require.False(t, res.Success)
}

func TestCapCaptchaVerifier_AllowsPrivateHostOnlyForEnvOverride(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/site-123/siteverify", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer otherSrv.Close()

	verifier := NewCapCaptchaVerifier()

	// 未配置 CAP_CAPTCHA_VERIFY_ENDPOINT 时，回环/内网地址必须被 SSRF 校验拒绝。
	_, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "cap-token")
	require.Error(t, err)

	// 配置环境变量后，仅命中该内网地址的请求放行，其他内网地址仍然被 SSRF 拦截。
	t.Setenv(service.CapCaptchaVerifyEndpointEnv, srv.URL)

	res, err := verifier.VerifyToken(context.Background(), srv.URL+"/site-123/siteverify", "secret-xyz", "cap-token")
	require.NoError(t, err)
	require.True(t, res.Success)

	_, err = verifier.VerifyToken(context.Background(), otherSrv.URL+"/site-123/siteverify", "secret-xyz", "cap-token")
	require.Error(t, err)
}
