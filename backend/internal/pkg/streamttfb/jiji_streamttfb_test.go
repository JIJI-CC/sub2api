package streamttfb

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWrapResponse_RecordsFirstByteOnKeepaliveComment(t *testing.T) {
	ctx := WithTracker(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream; charset=utf-8"}},
		Body:       pr,
	}

	start := time.Now().Add(-35 * time.Millisecond)
	WrapResponse(req, resp, start)

	go func() {
		_, _ = io.WriteString(pw, ": keepalive\n\n")
		time.Sleep(150 * time.Millisecond)
		_, _ = io.WriteString(pw, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
		_ = pw.Close()
	}()

	// 先读首帧 ": keepalive\n\n"
	buf := make([]byte, 64)
	n, readErr := resp.Body.Read(buf)
	if readErr != nil || n == 0 {
		t.Fatalf("read first chunk: n=%d err=%v", n, readErr)
	}
	// 继续读完整个流（等待 150ms 后的正文）
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	fallback := 220
	got := ResolveFirstTokenMs(ctx, true, &fallback)
	if got == nil {
		t.Fatal("expected non-nil TTFB")
	}
	if *got >= 140 {
		t.Fatalf("expected TTFB captured at : keepalive (<140ms), got %dms", *got)
	}
	if *got < 25 {
		t.Fatalf("expected TTFB >= 25ms, got %dms", *got)
	}
}

func TestWrapResponse_FailoverResetsPreviousAttempt(t *testing.T) {
	ctx := WithTracker(context.Background())

	// 第一次尝试：收到 200 + ": keepalive\n\n"（记录 ~300ms），随后流内报错切号
	req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	resp1 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(": keepalive\n\nevent: error\ndata: {}\n\n")),
	}
	WrapResponse(req1, resp1, time.Now().Add(-300*time.Millisecond))
	_, _ = io.ReadAll(resp1.Body)

	// 第二次尝试：切换到新上游，快速在 ~20ms 返回首字节
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	resp2 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(": keepalive\n\ndata: {}\n\n")),
	}
	WrapResponse(req2, resp2, time.Now().Add(-20*time.Millisecond))
	_, _ = io.ReadAll(resp2.Body)

	got := ResolveFirstTokenMs(ctx, true, nil)
	if got == nil || *got >= 150 {
		t.Fatalf("expected second attempt TTFB (<150ms), got %v", got)
	}
}

func TestWrapResponse_FailoverToNonSSEClearsStaleTTFB_AndAuxGetPreservesIt(t *testing.T) {
	ctx := WithTracker(context.Background())

	// 流式 SSE 尝试记录了 ~40ms
	req1, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/responses", nil)
	resp1 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(": keepalive\n\n")),
	}
	WrapResponse(req1, resp1, time.Now().Add(-40*time.Millisecond))
	_, _ = io.ReadAll(resp1.Body)

	// 辅助 GET 请求（例如生图 URL 回填下载 image/png）不得清空已记录的流式 TTFB
	auxGet, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://cdn.example.com/a.png", nil)
	auxResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"image/png"}},
		Body:       io.NopCloser(strings.NewReader("PNG")),
	}
	WrapResponse(auxGet, auxResp, time.Now())
	if got := ResolveFirstTokenMs(ctx, true, nil); got == nil {
		t.Fatal("auxiliary GET should not clear recorded SSE TTFB")
	}

	// 若切号重试到返回 application/json 的 POST 200，则必须清空前一次失败 SSE 的记录
	reqJSON, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.example.com/v1/responses", nil)
	respJSON := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"id":"resp_1"}`)),
	}
	WrapResponse(reqJSON, respJSON, time.Now())
	if got := ResolveFirstTokenMs(ctx, false, nil); got != nil {
		t.Fatalf("non-stream fallback should be nil, got %v", *got)
	}
	if got := ResolveFirstTokenMs(ctx, true, nil); got != nil {
		t.Fatalf("POST non-SSE response should have cleared stale TTFB, got %v", *got)
	}
}

func TestCopyTracker_PreservesAcrossDetachedUsageContext(t *testing.T) {
	reqCtx := WithTracker(context.Background())
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(": keepalive\n\n")),
	}
	WrapResponse(req, resp, time.Now().Add(-55*time.Millisecond))
	_, _ = io.ReadAll(resp.Body)

	workerCtx := CopyTracker(reqCtx, context.Background())
	got := ResolveFirstTokenMs(workerCtx, true, nil)
	if got == nil || *got < 40 {
		t.Fatalf("expected copied tracker TTFB >= 40ms, got %v", got)
	}
}
