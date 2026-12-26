package repository

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/manifoldip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamttfb"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestHTTPUpstream_ManifoldHeadersOnlyForListedHosts(t *testing.T) {
	var manifoldGotIP, manifoldGotUser string
	manifoldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manifoldGotIP = r.Header.Get(manifoldip.Header)
		manifoldGotUser = r.Header.Get(manifoldip.EndUserHeader)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(manifoldSrv.Close)

	var otherGotIP, otherGotUser string
	otherSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		otherGotIP = r.Header.Get(manifoldip.Header)
		otherGotUser = r.Header.Get(manifoldip.EndUserHeader)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(otherSrv.Close)

	// manifoldSrv 使用 127.0.0.1；otherSrv 通过 localhost 访问，确保主机名不同
	manifoldURL, err := url.Parse(manifoldSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	otherURL, err := url.Parse(otherSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	otherURL.Host = "localhost:" + otherURL.Port()

	t.Setenv(manifoldip.HostsEnv, manifoldURL.Hostname())

	upstream := NewHTTPUpstream(nil)
	ctx := manifoldip.WithClientIP(context.Background(), "203.0.113.55")
	ctx = manifoldip.WithEndUserID(ctx, 108)

	// 1. 发往 Manifold 主机（带端口）：写入真实 IP 与终端用户 ID，并覆盖伪造头
	req1, err := http.NewRequestWithContext(ctx, http.MethodPost, manifoldSrv.URL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req1.Header.Set(manifoldip.Header, "9.9.9.9")
	req1.Header["x-manifold-end-user"] = []string{"spoofed"}
	resp1, err := upstream.Do(req1, "", 1, 1)
	if err != nil {
		t.Fatalf("Do manifold: %v", err)
	}
	_ = resp1.Body.Close()

	if manifoldGotIP != "203.0.113.55" {
		t.Fatalf("manifold %s = %q, want 203.0.113.55", manifoldip.Header, manifoldGotIP)
	}
	if manifoldGotUser != "108" {
		t.Fatalf("manifold %s = %q, want 108", manifoldip.EndUserHeader, manifoldGotUser)
	}

	// 2. 发往非 Manifold 主机：两个头必须都被删除
	req2, err := http.NewRequestWithContext(ctx, http.MethodPost, otherURL.String()+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req2.Header.Set(manifoldip.Header, "9.9.9.9")
	req2.Header.Set(manifoldip.EndUserHeader, "999")
	resp2, err := upstream.Do(req2, "", 2, 1)
	if err != nil {
		t.Fatalf("Do other: %v", err)
	}
	_ = resp2.Body.Close()

	if otherGotIP != "" || otherGotUser != "" {
		t.Fatalf("other host leaked headers: ip=%q user=%q", otherGotIP, otherGotUser)
	}
}

func TestHTTPUpstream_ManifoldHeadersStrippedOnRedirectOutsideAllowlist(t *testing.T) {
	var outsideGotIP, outsideGotUser string
	outsideSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		outsideGotIP = r.Header.Get(manifoldip.Header)
		outsideGotUser = r.Header.Get(manifoldip.EndUserHeader)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(outsideSrv.Close)

	outsideURL, err := url.Parse(outsideSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	outsideURL.Host = "localhost:" + outsideURL.Port()

	var manifoldSawIP, manifoldSawUser string
	manifoldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		manifoldSawIP = r.Header.Get(manifoldip.Header)
		manifoldSawUser = r.Header.Get(manifoldip.EndUserHeader)
		http.Redirect(w, r, outsideURL.String()+"/landed", http.StatusFound)
	}))
	t.Cleanup(manifoldSrv.Close)

	manifoldURL, err := url.Parse(manifoldSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(manifoldip.HostsEnv, manifoldURL.Hostname())

	upstream := NewHTTPUpstream(nil)
	ctx := manifoldip.WithClientIP(context.Background(), "203.0.113.88")
	ctx = manifoldip.WithEndUserID(ctx, 204)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifoldSrv.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := upstream.Do(req, "", 1, 1)
	if err != nil {
		t.Fatalf("Do redirect: %v", err)
	}
	_ = resp.Body.Close()

	if manifoldSawIP != "203.0.113.88" || manifoldSawUser != "204" {
		t.Fatalf("first hop expected headers, got ip=%q user=%q", manifoldSawIP, manifoldSawUser)
	}
	if outsideGotIP != "" || outsideGotUser != "" {
		t.Fatalf("redirected outside host leaked headers: ip=%q user=%q", outsideGotIP, outsideGotUser)
	}
}

func TestHTTPUpstream_ManifoldRedirectPreservesRedirectsDisabled(t *testing.T) {
	manifoldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://example.com/nope", http.StatusFound)
	}))
	t.Cleanup(manifoldSrv.Close)

	manifoldURL, err := url.Parse(manifoldSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(manifoldip.HostsEnv, manifoldURL.Hostname())

	upstream := NewHTTPUpstream(nil)
	ctx := service.WithHTTPUpstreamRedirectsDisabled(context.Background())
	ctx = manifoldip.WithClientIP(ctx, "203.0.113.88")

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifoldSrv.URL+"/start", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := upstream.Do(req, "", 1, 1)
	if err != nil {
		t.Fatalf("Do redirects disabled: %v", err)
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d, want 302", resp.StatusCode)
	}
}

func TestHTTPUpstream_DoWithTLSAppliesAndStripsManifoldHeaders(t *testing.T) {
	var gotIP, gotUser string
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIP = r.Header.Get(manifoldip.Header)
		gotUser = r.Header.Get(manifoldip.EndUserHeader)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(tlsSrv.Close)

	srvURL, err := url.Parse(tlsSrv.URL)
	if err != nil {
		t.Fatal(err)
	}

	upstream := NewHTTPUpstream(nil)
	profile := &tlsfingerprint.Profile{Name: "test-profile"}
	ctx := manifoldip.WithClientIP(context.Background(), "198.51.100.42")
	ctx = manifoldip.WithEndUserID(ctx, 77)

	// 1. 未列入白名单时：DoWithTLS 也会在发包前先剥离伪造头（自签证书握手失败不影响请求头已被清洗）
	t.Setenv(manifoldip.HostsEnv, "")
	reqStrip, err := http.NewRequestWithContext(ctx, http.MethodPost, tlsSrv.URL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	reqStrip.Header.Set(manifoldip.Header, "1.1.1.1")
	reqStrip.Header.Set(manifoldip.EndUserHeader, "999")
	_, _ = upstream.DoWithTLS(reqStrip, "", 1, 1, profile)
	if reqStrip.Header.Get(manifoldip.Header) != "" || reqStrip.Header.Get(manifoldip.EndUserHeader) != "" {
		t.Fatalf("DoWithTLS did not strip headers for non-manifold host: %v", reqStrip.Header)
	}

	// 2. 列入白名单时：DoWithTLS 写入客户端 IP 与终端用户 ID（以及 http:// 回退分支）
	t.Setenv(manifoldip.HostsEnv, srvURL.Hostname())
	reqApply, err := http.NewRequestWithContext(ctx, http.MethodPost, tlsSrv.URL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	// 自签证书下 TLS 握手会报错，但 manifoldip.Apply 已在建连前写入 reqApply.Header；
	// 同时验证 profile=nil 走真实连接也能收到（覆盖 DoWithTLS 入口）
	_, _ = upstream.DoWithTLS(reqApply, "", 1, 1, profile)
	if reqApply.Header.Get(manifoldip.Header) != "198.51.100.42" || reqApply.Header.Get(manifoldip.EndUserHeader) != "77" {
		t.Fatalf("DoWithTLS did not apply manifold headers: %v", reqApply.Header)
	}

	// 再测 http:// + 非 nil profile 回退路径真实发包
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIP = r.Header.Get(manifoldip.Header)
		gotUser = r.Header.Get(manifoldip.EndUserHeader)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(httpSrv.Close)
	httpURL, _ := url.Parse(httpSrv.URL)
	t.Setenv(manifoldip.HostsEnv, httpURL.Hostname())
	reqHTTP, err := http.NewRequestWithContext(ctx, http.MethodPost, httpSrv.URL+"/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := upstream.DoWithTLS(reqHTTP, "", 2, 1, profile)
	if err != nil {
		t.Fatalf("DoWithTLS http fallback: %v", err)
	}
	_ = resp.Body.Close()
	if gotIP != "198.51.100.42" || gotUser != "77" {
		t.Fatalf("DoWithTLS http fallback got ip=%q user=%q", gotIP, gotUser)
	}
}

func TestHTTPUpstream_CapturesManifoldFirstByteKeepaliveAsTTFB(t *testing.T) {
	// 模拟 Manifold：上游首字节到达时立即写出 200 text/event-stream 与 ": keepalive\n\n" 并 Flush，
	// 思考 160ms 后才发出首个正文 SSE 事件。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, ": keepalive\n\n")
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		time.Sleep(160 * time.Millisecond)
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
	}))
	t.Cleanup(srv.Close)

	upstream := NewHTTPUpstream(nil)
	ctx := streamttfb.WithTracker(context.Background())

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := upstream.Do(req, "", 1, 1)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	// 先读取首帧 ": keepalive\n\n"，再读完延迟的正文流
	buf := make([]byte, 32)
	if _, err := resp.Body.Read(buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	contentTTFT := 175
	ttfb := streamttfb.ResolveFirstTokenMs(ctx, true, &contentTTFT)
	if ttfb == nil {
		t.Fatal("expected recorded TTFB")
	}
	if *ttfb >= 120 {
		t.Fatalf("expected TTFB stopped at : keepalive (<120ms), got %dms (content arrived after 160ms)", *ttfb)
	}
}
