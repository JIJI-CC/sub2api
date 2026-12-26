package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/manifoldip"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

type jijiStubAPIKeyRepo struct {
	service.APIKeyRepository
	getByKey func(ctx context.Context, key string) (*service.APIKey, error)
}

func (r *jijiStubAPIKeyRepo) GetByKey(ctx context.Context, key string) (*service.APIKey, error) {
	return r.getByKey(ctx, key)
}

func (r *jijiStubAPIKeyRepo) GetByKeyForAuth(ctx context.Context, key string) (*service.APIKey, error) {
	return r.getByKey(ctx, key)
}

func (r *jijiStubAPIKeyRepo) UpdateLastUsed(context.Context, int64, time.Time) error {
	return nil
}

func TestManifoldClientIPMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv(manifoldip.HostsEnv, "gw.manifold.internal")

	t.Run("uses trusted proxy when raw forwarded ip trust is disabled", func(t *testing.T) {
		cfg := &config.Config{}
		cfg.Security.TrustForwardedIPForAPIKeyACL = false

		r := gin.New()
		if err := r.SetTrustedProxies([]string{"10.0.0.1/32"}); err != nil {
			t.Fatal(err)
		}
		r.Use(SessionBindingContext(cfg))
		r.Use(ManifoldClientIP())

		var gotIP string
		r.GET("/ping", func(c *gin.Context) {
			upReq, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, "https://gw.manifold.internal/v1/messages", nil)
			manifoldip.Apply(upReq)
			gotIP = upReq.Header.Get(manifoldip.Header)
			c.Status(http.StatusOK)
		})

		// 来自不可信直连地址，即使伪造 X-Forwarded-For / CF-Connecting-IP 也不采信
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "198.51.100.25:43210"
		req.Header.Set("CF-Connecting-IP", "1.2.3.4")
		req.Header.Set("X-Forwarded-For", "5.6.7.8")
		r.ServeHTTP(w, req)

		if gotIP != "198.51.100.25" {
			t.Fatalf("untrusted remote: got %q, want 198.51.100.25", gotIP)
		}

		// 来自可信反代 10.0.0.1，则采信 X-Forwarded-For
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/ping", nil)
		req.RemoteAddr = "10.0.0.1:43210"
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		r.ServeHTTP(w, req)

		if gotIP != "203.0.113.9" {
			t.Fatalf("trusted proxy: got %q, want 203.0.113.9", gotIP)
		}
	})
}

func TestAPIKeyAuthInjectsManifoldEndUser(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv(manifoldip.HostsEnv, "gw.manifold.internal")

	group := &service.Group{
		ID:       101,
		Name:     "g1",
		Status:   service.StatusActive,
		Platform: service.PlatformAnthropic,
		Hydrated: true,
	}
	user := &service.User{
		ID:          42,
		Role:        service.RoleUser,
		Status:      service.StatusActive,
		Balance:     10,
		Concurrency: 3,
	}
	apiKey := &service.APIKey{
		ID:      100,
		UserID:  user.ID,
		Key:     "test-manifold-key",
		Status:  service.StatusActive,
		User:    user,
		Group:   group,
		GroupID: &group.ID,
	}
	apiKeyRepo := &jijiStubAPIKeyRepo{
		getByKey: func(ctx context.Context, key string) (*service.APIKey, error) {
			if key != apiKey.Key {
				return nil, service.ErrAPIKeyNotFound
			}
			clone := *apiKey
			return &clone, nil
		},
	}

	cfg := &config.Config{RunMode: config.RunModeSimple}
	apiKeyService := service.NewAPIKeyService(apiKeyRepo, nil, nil, nil, nil, nil, cfg)

	cases := []struct {
		name       string
		middleware gin.HandlerFunc
		headerName string
	}{
		{
			name:       "standard api key auth",
			middleware: gin.HandlerFunc(NewAPIKeyAuthMiddleware(apiKeyService, nil, cfg)),
			headerName: "x-api-key",
		},
		{
			name:       "google api key auth",
			middleware: APIKeyAuthWithSubscriptionGoogle(apiKeyService, nil, cfg),
			headerName: "x-goog-api-key",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			r.Use(tc.middleware)

			var gotManifoldUser, gotOtherUser string
			r.GET("/v1/test", func(c *gin.Context) {
				manifoldReq, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
				manifoldip.Apply(manifoldReq)
				gotManifoldUser = manifoldReq.Header.Get(manifoldip.EndUserHeader)

				otherReq, _ := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, "https://api.anthropic.com/v1/messages", nil)
				otherReq.Header.Set(manifoldip.EndUserHeader, "spoofed")
				manifoldip.Apply(otherReq)
				gotOtherUser = otherReq.Header.Get(manifoldip.EndUserHeader)
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/v1/test", nil)
			req.Header.Set(tc.headerName, apiKey.Key)
			r.ServeHTTP(w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if gotManifoldUser != "42" {
				t.Fatalf("manifold %s = %q, want 42", manifoldip.EndUserHeader, gotManifoldUser)
			}
			if gotOtherUser != "" {
				t.Fatalf("other host leaked %s = %q", manifoldip.EndUserHeader, gotOtherUser)
			}
		})
	}
}
