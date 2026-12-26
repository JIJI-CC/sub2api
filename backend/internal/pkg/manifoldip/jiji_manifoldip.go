// Package manifoldip 把客户端 IP 与终端用户 ID 告诉作为上游的 Manifold 网关。
package manifoldip

import (
	"context"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

const (
	Header        = "X-Manifold-Client-IP"
	EndUserHeader = "X-Manifold-End-User"

	// HostsEnv 是逗号分隔的 Manifold 网关主机名（不含端口）；为空时不发送。
	HostsEnv = "MANIFOLD_CLIENT_IP_HOSTS"

	maxEndUserLength = 128
)

type (
	clientIPCtxKey struct{}
	endUserCtxKey  struct{}
)

func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPCtxKey{}, ip)
}

func WithEndUser(ctx context.Context, endUser string) context.Context {
	return context.WithValue(ctx, endUserCtxKey{}, endUser)
}

func WithEndUserID(ctx context.Context, userID int64) context.Context {
	if userID <= 0 {
		return ctx
	}
	return WithEndUser(ctx, strconv.FormatInt(userID, 10))
}

// Apply 仅在发往 MANIFOLD_CLIENT_IP_HOSTS 列表中的 Manifold 网关时，
// 写入客户端 IP（X-Manifold-Client-IP）和已鉴权的终端用户 ID（X-Manifold-End-User）。
// 其余上游请求以及未取到合法值的情况一律删除这两个头（含任意大小写变体），
// 防止客户端伪造或泄漏给其他上游。
func Apply(req *http.Request) {
	if req == nil || req.URL == nil {
		return
	}
	if req.Header != nil {
		deleteHeaderFold(req.Header, Header)
		deleteHeaderFold(req.Header, EndUserHeader)
	}

	if !isManifoldHost(req.URL.Hostname()) {
		return
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}

	ctx := req.Context()
	if rawIP, _ := ctx.Value(clientIPCtxKey{}).(string); rawIP != "" {
		if ip, err := netip.ParseAddr(strings.TrimSpace(rawIP)); err == nil && ip.Zone() == "" {
			req.Header.Set(Header, ip.Unmap().String())
		}
	}
	if rawEndUser, _ := ctx.Value(endUserCtxKey{}).(string); rawEndUser != "" {
		if endUser, ok := normalizeEndUser(rawEndUser); ok {
			req.Header.Set(EndUserHeader, endUser)
		}
	}
}

func isManifoldHost(host string) bool {
	if host == "" {
		return false
	}
	for _, item := range strings.Split(os.Getenv(HostsEnv), ",") {
		if item = strings.TrimSpace(item); item != "" && strings.EqualFold(item, host) {
			return true
		}
	}
	return false
}

// deleteHeaderFold 删除所有大小写变体的同名头，覆盖非 canonical wire-casing 键。
func deleteHeaderFold(h http.Header, name string) {
	for existing := range h {
		if strings.EqualFold(existing, name) {
			delete(h, existing)
		}
	}
}

// normalizeEndUser 校验终端用户标识：仅允许字母、数字与 -_.:@，最长 128 字符（与 Manifold 网关规则一致）。
func normalizeEndUser(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" || len(v) > maxEndUserLength {
		return "", false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		valid := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '@'
		if !valid {
			return "", false
		}
	}
	return v, true
}
