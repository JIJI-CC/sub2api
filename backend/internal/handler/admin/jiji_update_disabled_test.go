package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type jijiMemoryUpdateCache struct {
	data string
}

func (c *jijiMemoryUpdateCache) GetUpdateInfo(context.Context) (string, error) {
	if c.data == "" {
		return "", errors.New("cache miss")
	}
	return c.data, nil
}

func (c *jijiMemoryUpdateCache) SetUpdateInfo(_ context.Context, data string, _ time.Duration) error {
	c.data = data
	return nil
}

type jijiStubGitHubReleaseClient struct {
	release *service.GitHubRelease
	err     error
	calls   int
}

func (c *jijiStubGitHubReleaseClient) FetchLatestRelease(context.Context, string) (*service.GitHubRelease, error) {
	c.calls++
	if c.err != nil {
		return nil, c.err
	}
	return c.release, nil
}

func (c *jijiStubGitHubReleaseClient) FetchRecentReleases(context.Context, string, int) ([]*service.GitHubRelease, error) {
	return nil, errors.New("unexpected FetchRecentReleases call")
}

func (c *jijiStubGitHubReleaseClient) DownloadFile(context.Context, string, string, int64) error {
	return errors.New("unexpected DownloadFile call")
}

func (c *jijiStubGitHubReleaseClient) FetchChecksumFile(context.Context, string) ([]byte, error) {
	return nil, errors.New("unexpected FetchChecksumFile call")
}

type jijiStubUpdateChecker struct {
	info *service.UpdateInfo
	err  error
}

func (s *jijiStubUpdateChecker) CheckUpdate(context.Context, bool) (*service.UpdateInfo, error) {
	return s.info, s.err
}

func TestJijiUpdateDisabledCheckUpdateReportsUpstreamAndForcesSourceBuildType(t *testing.T) {
	ctx := context.Background()
	cache := &jijiMemoryUpdateCache{}
	gh := &jijiStubGitHubReleaseClient{
		release: &service.GitHubRelease{
			TagName:     "v0.2.33",
			Name:        "v0.2.33",
			Body:        "release notes",
			PublishedAt: "2026-12-28T00:00:00Z",
			HTMLURL:     "https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.33",
		},
	}

	d := NewJijiUpdateDisabled(service.NewUpdateService(cache, gh, "0.2.32-jiji.3", "release"))

	// First check fetches upstream and detects update despite -jiji.3 suffix.
	info, err := d.CheckUpdate(ctx, false)
	if err != nil {
		t.Fatalf("CheckUpdate: %v", err)
	}
	if !info.HasUpdate || info.CurrentVersion != "0.2.32-jiji.3" || info.LatestVersion != "0.2.33" || info.BuildType != "source" || info.Cached {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.ReleaseInfo == nil || info.ReleaseInfo.HTMLURL != "https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.33" {
		t.Fatalf("unexpected release info: %+v", info.ReleaseInfo)
	}
	if gh.calls != 1 {
		t.Fatalf("github calls = %d, want 1", gh.calls)
	}

	// Second non-forced check hits cache and still forces BuildType=source.
	cachedInfo, err := d.CheckUpdate(ctx, false)
	if err != nil {
		t.Fatalf("cached CheckUpdate: %v", err)
	}
	if !cachedInfo.Cached || !cachedInfo.HasUpdate || cachedInfo.LatestVersion != "0.2.33" || cachedInfo.BuildType != "source" {
		t.Fatalf("unexpected cached info: %+v", cachedInfo)
	}
	if gh.calls != 1 {
		t.Fatalf("github calls after cache hit = %d, want 1", gh.calls)
	}

	// Forced refresh bypasses cache and observes newer upstream release.
	gh.release = &service.GitHubRelease{
		TagName: "v0.2.34",
		Name:    "v0.2.34",
		HTMLURL: "https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.34",
	}
	forcedInfo, err := d.CheckUpdate(ctx, true)
	if err != nil {
		t.Fatalf("forced CheckUpdate: %v", err)
	}
	if forcedInfo.Cached || !forcedInfo.HasUpdate || forcedInfo.LatestVersion != "0.2.34" || forcedInfo.BuildType != "source" {
		t.Fatalf("unexpected forced info: %+v", forcedInfo)
	}
	if gh.calls != 2 {
		t.Fatalf("github calls after force refresh = %d, want 2", gh.calls)
	}
}

func TestJijiUpdateDisabledCheckUpdateSameBaseVersionUpToDate(t *testing.T) {
	ctx := context.Background()
	cache := &jijiMemoryUpdateCache{}
	gh := &jijiStubGitHubReleaseClient{
		release: &service.GitHubRelease{
			TagName: "v0.2.33",
			HTMLURL: "https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.33",
		},
	}

	d := NewJijiUpdateDisabled(service.NewUpdateService(cache, gh, "0.2.33-jiji.1", "release"))
	info, err := d.CheckUpdate(ctx, true)
	if err != nil {
		t.Fatalf("CheckUpdate: %v", err)
	}
	if info.HasUpdate || info.CurrentVersion != "0.2.33-jiji.1" || info.LatestVersion != "0.2.33" || info.BuildType != "source" {
		t.Fatalf("unexpected info: %+v", info)
	}
}

func TestJijiUpdateDisabledCheckUpdateGitHubErrorAndEdgeCases(t *testing.T) {
	ctx := context.Background()

	// GitHub error without cache returns warning and still reports BuildType=source.
	d := NewJijiUpdateDisabled(service.NewUpdateService(
		&jijiMemoryUpdateCache{},
		&jijiStubGitHubReleaseClient{err: errors.New("github unreachable")},
		"0.2.33-jiji.1",
		"release",
	))
	info, err := d.CheckUpdate(ctx, true)
	if err != nil {
		t.Fatalf("CheckUpdate on github error: %v", err)
	}
	if info.HasUpdate || info.BuildType != "source" || info.Warning == "" {
		t.Fatalf("unexpected fallback info: %+v", info)
	}

	// Nil UpdateService does not panic.
	nilSvc := NewJijiUpdateDisabled(nil)
	nilInfo, err := nilSvc.CheckUpdate(ctx, false)
	if err != nil || nilInfo == nil || nilInfo.BuildType != "source" {
		t.Fatalf("nil service CheckUpdate = (%+v, %v), want non-nil source info", nilInfo, err)
	}

	// Returned UpdateInfo is copied so underlying struct is not mutated.
	orig := &service.UpdateInfo{
		CurrentVersion: "0.2.33-jiji.1",
		LatestVersion:  "0.2.34",
		HasUpdate:      true,
		BuildType:      "release",
	}
	wrapped := &JijiUpdateDisabled{updateSvc: &jijiStubUpdateChecker{info: orig}}
	copied, err := wrapped.CheckUpdate(ctx, false)
	if err != nil {
		t.Fatalf("wrapped CheckUpdate: %v", err)
	}
	if copied.BuildType != "source" || orig.BuildType != "release" {
		t.Fatalf("copied.BuildType=%q orig.BuildType=%q, want source and release", copied.BuildType, orig.BuildType)
	}

	// Underlying error is propagated cleanly.
	wantErr := errors.New("boom")
	errWrapped := &JijiUpdateDisabled{updateSvc: &jijiStubUpdateChecker{err: wantErr}}
	if _, err := errWrapped.CheckUpdate(ctx, false); !errors.Is(err, wantErr) {
		t.Fatalf("got err %v, want %v", err, wantErr)
	}
}

func TestJijiUpdateDisabledBlocksMutationsAndRollback(t *testing.T) {
	d := NewJijiUpdateDisabled(nil)
	ctx := context.Background()

	_, listErr := d.ListRollbackVersions(ctx)
	for name, err := range map[string]error{
		"PerformUpdate":        d.PerformUpdate(ctx),
		"Rollback":             d.Rollback(),
		"ListRollbackVersions": listErr,
		"RollbackToVersion":    d.RollbackToVersion(ctx, "0.2.32"),
	} {
		if !errors.Is(err, service.ErrOnlineUpdateDisabled) {
			t.Errorf("%s: got %v, want ErrOnlineUpdateDisabled", name, err)
		}
	}
}

func TestJijiUpdateDisabledSystemHandlerHTTPContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	service.SetDefaultIdempotencyCoordinator(nil)
	t.Cleanup(func() {
		service.SetDefaultIdempotencyCoordinator(nil)
	})

	cache := &jijiMemoryUpdateCache{}
	gh := &jijiStubGitHubReleaseClient{
		release: &service.GitHubRelease{
			TagName: "v0.2.33",
			Name:    "v0.2.33",
			HTMLURL: "https://github.com/Wei-Shaw/sub2api/releases/tag/v0.2.33",
		},
	}
	updateSvc := NewJijiUpdateDisabled(service.NewUpdateService(cache, gh, "0.2.32-jiji.3", "release"))
	lockSvc := service.NewSystemOperationLockService(newMemoryIdempotencyRepoStub(), service.IdempotencyConfig{
		ProcessingTimeout:  time.Second,
		SystemOperationTTL: time.Minute,
	})
	handler := NewSystemHandler(updateSvc, lockSvc)

	router := gin.New()
	router.GET("/api/v1/admin/system/version", handler.GetVersion)
	router.GET("/api/v1/admin/system/check-updates", handler.CheckUpdates)
	router.GET("/api/v1/admin/system/rollback-versions", handler.GetRollbackVersions)
	router.POST("/api/v1/admin/system/update", handler.PerformUpdate)
	router.POST("/api/v1/admin/system/rollback", handler.Rollback)

	// GET /version returns current version.
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/system/version", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /version status = %d, want 200", rec.Code)
		}
		var body struct {
			Code int `json:"code"`
			Data struct {
				Version string `json:"version"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal /version: %v", err)
		}
		if body.Data.Version != "0.2.32-jiji.3" {
			t.Fatalf("version = %q, want 0.2.32-jiji.3", body.Data.Version)
		}
	}

	// GET /check-updates reports upstream update while forcing build_type=source.
	{
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/system/check-updates?force=true", nil)
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /check-updates status = %d, want 200", rec.Code)
		}
		var body struct {
			Code int                `json:"code"`
			Data service.UpdateInfo `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal /check-updates: %v", err)
		}
		if !body.Data.HasUpdate || body.Data.LatestVersion != "0.2.33" || body.Data.BuildType != "source" {
			t.Fatalf("unexpected /check-updates data: %+v", body.Data)
		}
	}

	// Disabled endpoints all return HTTP 403 with reason ONLINE_UPDATE_DISABLED.
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{name: "GET rollback-versions", method: http.MethodGet, path: "/api/v1/admin/system/rollback-versions"},
		{name: "POST update", method: http.MethodPost, path: "/api/v1/admin/system/update"},
		{name: "POST rollback legacy", method: http.MethodPost, path: "/api/v1/admin/system/rollback"},
		{name: "POST rollback version", method: http.MethodPost, path: "/api/v1/admin/system/rollback", body: `{"version":"0.2.32"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			var req *http.Request
			if tc.body != "" {
				req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
			} else {
				req = httptest.NewRequest(tc.method, tc.path, nil)
			}
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
			}
			var errBody struct {
				Code   int    `json:"code"`
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
				t.Fatalf("unmarshal error body: %v", err)
			}
			if errBody.Code != http.StatusForbidden || errBody.Reason != "ONLINE_UPDATE_DISABLED" {
				t.Fatalf("got code=%d reason=%q, want 403 ONLINE_UPDATE_DISABLED", errBody.Code, errBody.Reason)
			}
		})
	}
}
