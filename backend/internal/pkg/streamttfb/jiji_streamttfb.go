// Package streamttfb 记录上游 SSE 流式响应的首字节到达耗时（TTFB），
// 用于接住 Manifold 网关在首个 2xx 上游首字节时发出的 ": keepalive\n\n" 注释心跳，
// 以及各上游的首条 SSE 数据，同时不触碰各平台的流内错误处理与首字前切号判断。
package streamttfb

import (
	"context"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
)

type trackerCtxKey struct{}

// Tracker 保存当前入站请求最新一次 2xx SSE 尝试的首字节耗时。
type Tracker struct {
	mu          sync.Mutex
	gen         uint64
	firstByteMs *int
}

// WithTracker 在入站请求 context 中挂载 TTFB 追踪器。
func WithTracker(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, trackerCtxKey{}, &Tracker{})
}

// CopyTracker 将 parent 中的追踪器复制到后台异步任务 context（如异步计费 worker）。
func CopyTracker(parent, dst context.Context) context.Context {
	if dst == nil {
		dst = context.Background()
	}
	if t := fromContext(parent); t != nil {
		return context.WithValue(dst, trackerCtxKey{}, t)
	}
	return dst
}

func fromContext(ctx context.Context) *Tracker {
	if ctx == nil {
		return nil
	}
	t, _ := ctx.Value(trackerCtxKey{}).(*Tracker)
	return t
}

func (t *Tracker) reset() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gen++
	t.firstByteMs = nil
	return t.gen
}

func (t *Tracker) record(gen uint64, ms int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gen == gen && t.firstByteMs == nil {
		t.firstByteMs = &ms
	}
}

func (t *Tracker) load() *int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.firstByteMs == nil {
		return nil
	}
	v := *t.firstByteMs
	return &v
}

// WrapResponse 在上游返回 2xx text/event-stream 时包装 resp.Body：
// 第一次读到非空字节（含 ": keepalive\n\n" 注释行）即停表记录 TTFB。
// 若同一次请求后续发生账号切号重试，新的 POST 2xx 尝试会重置前一次失败尝试的记录。
func WrapResponse(req *http.Request, resp *http.Response, attemptStart time.Time) {
	if req == nil || resp == nil || resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return
	}
	tracker := fromContext(req.Context())
	if tracker == nil {
		return
	}
	isSSE := isEventStream(resp.Header.Get("Content-Type"))
	if !isSSE && req.Method != http.MethodPost {
		return
	}
	gen := tracker.reset()
	if !isSSE || resp.Body == nil {
		return
	}
	resp.Body = &firstByteBody{
		ReadCloser:   resp.Body,
		tracker:      tracker,
		attemptStart: attemptStart,
		gen:          gen,
	}
}

// ResolveFirstTokenMs 在流式请求结束时优先返回记录到的首字节 TTFB；
// 非流式请求或未经过 HTTP SSE 追踪的路径（如 WebSocket、单测桩）回退到原有 fallback。
func ResolveFirstTokenMs(ctx context.Context, useStreamTTFB bool, fallback *int) *int {
	if !useStreamTTFB {
		return fallback
	}
	tracker := fromContext(ctx)
	if tracker == nil {
		return fallback
	}
	if ms := tracker.load(); ms != nil {
		return ms
	}
	return fallback
}

type firstByteBody struct {
	io.ReadCloser
	tracker      *Tracker
	attemptStart time.Time
	gen          uint64
	once         sync.Once
}

func (b *firstByteBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 {
		b.once.Do(func() {
			ms := int(time.Since(b.attemptStart).Milliseconds())
			if ms < 0 {
				ms = 0
			}
			b.tracker.record(b.gen, ms)
		})
	}
	return n, err
}

func isEventStream(contentType string) bool {
	if strings.TrimSpace(contentType) == "" {
		return false
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.Contains(strings.ToLower(contentType), "text/event-stream")
	}
	return strings.EqualFold(mediaType, "text/event-stream")
}
