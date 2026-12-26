package manifoldip

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestApply_ManifoldHostWithPortAndCaseInsensitive(t *testing.T) {
	t.Setenv(HostsEnv, " gw.manifold.internal , API.MANIFOLD.EXAMPLE ")

	ctx := WithClientIP(context.Background(), "203.0.113.10")
	ctx = WithEndUserID(ctx, 42)

	for _, target := range []string{
		"https://gw.manifold.internal:8443/v1/messages",
		"http://api.manifold.example/v1/responses",
		"https://GW.MANIFOLD.INTERNAL/v1beta/models/gemini:generateContent",
	} {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, nil)
		if err != nil {
			t.Fatalf("new request %s: %v", target, err)
		}
		Apply(req)
		if got := req.Header.Get(Header); got != "203.0.113.10" {
			t.Errorf("%s: %s = %q, want 203.0.113.10", target, Header, got)
		}
		if got := req.Header.Get(EndUserHeader); got != "42" {
			t.Errorf("%s: %s = %q, want 42", target, EndUserHeader, got)
		}
	}
}

func TestApply_IPv4MappedIPv6Unmapped(t *testing.T) {
	t.Setenv(HostsEnv, "gw.manifold.internal")
	ctx := WithClientIP(context.Background(), "::ffff:198.51.100.7")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	Apply(req)
	if got := req.Header.Get(Header); got != "198.51.100.7" {
		t.Fatalf("%s = %q, want 198.51.100.7", Header, got)
	}
}

func TestApply_NonManifoldHostStripsAllVariants(t *testing.T) {
	t.Setenv(HostsEnv, "gw.manifold.internal")
	ctx := WithClientIP(context.Background(), "203.0.113.10")
	ctx = WithEndUserID(ctx, 42)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.openai.com/v1/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(Header, "1.2.3.4")
	req.Header.Set(EndUserHeader, "spoofed-user")
	// 模拟非 canonical wire-casing 键（如账号请求头覆写直接写入 map）
	req.Header["x-manifold-end-user"] = []string{"override-leak"}
	req.Header["x-manifold-client-ip"] = []string{"5.6.7.8"}

	Apply(req)
	for k := range req.Header {
		if strings.EqualFold(k, Header) || strings.EqualFold(k, EndUserHeader) {
			t.Fatalf("non-manifold upstream must not keep header %q: %v", k, req.Header[k])
		}
	}
}

func TestApply_EmptyHostsEnvStripsHeaders(t *testing.T) {
	t.Setenv(HostsEnv, "")
	ctx := WithClientIP(context.Background(), "203.0.113.10")
	ctx = WithEndUserID(ctx, 42)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(Header, "1.2.3.4")
	req.Header.Set(EndUserHeader, "999")

	Apply(req)
	if got := req.Header.Get(Header); got != "" {
		t.Fatalf("expected empty %s, got %q", Header, got)
	}
	if got := req.Header.Get(EndUserHeader); got != "" {
		t.Fatalf("expected empty %s, got %q", EndUserHeader, got)
	}
}

func TestApply_OverwritesClientSpoofedHeadersOnManifoldHost(t *testing.T) {
	t.Setenv(HostsEnv, "gw.manifold.internal")
	ctx := WithClientIP(context.Background(), "203.0.113.20")
	ctx = WithEndUserID(ctx, 7)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(Header, "127.0.0.1")
	req.Header["x-manifold-end-user"] = []string{"spoofed"}

	Apply(req)
	if vals := req.Header.Values(Header); len(vals) != 1 || vals[0] != "203.0.113.20" {
		t.Fatalf("%s = %v, want [203.0.113.20]", Header, vals)
	}
	if vals := req.Header.Values(EndUserHeader); len(vals) != 1 || vals[0] != "7" {
		t.Fatalf("%s = %v, want [7]", EndUserHeader, vals)
	}
	if _, rawExists := req.Header["x-manifold-end-user"]; rawExists {
		t.Fatalf("non-canonical key x-manifold-end-user should be removed")
	}
}

func TestApply_InvalidOrMissingValuesDoNotSend(t *testing.T) {
	t.Setenv(HostsEnv, "gw.manifold.internal")

	cases := []struct {
		name    string
		ip      string
		endUser string
	}{
		{name: "missing both"},
		{name: "invalid ip with port", ip: "203.0.113.10:1234", endUser: ""},
		{name: "multiple ips", ip: "203.0.113.10, 1.1.1.1", endUser: ""},
		{name: "ipv6 with zone rejected", ip: "fe80::1%eth0", endUser: ""},
		{name: "ipv6 zone spoofing rejected", ip: "2001:db8::1%foo, 1.2.3.4", endUser: ""},
		{name: "non-ip string", ip: "not-an-ip", endUser: "bad value with space"},
		{name: "too long end user", ip: "", endUser: strings.Repeat("a", 129)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.ip != "" {
				ctx = WithClientIP(ctx, tc.ip)
			}
			if tc.endUser != "" {
				ctx = WithEndUser(ctx, tc.endUser)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(Header, "9.9.9.9")
			req.Header.Set(EndUserHeader, "spoofed")

			Apply(req)
			if got := req.Header.Get(Header); got != "" {
				t.Errorf("expected %s to be omitted, got %q", Header, got)
			}
			if got := req.Header.Get(EndUserHeader); got != "" {
				t.Errorf("expected %s to be omitted, got %q", EndUserHeader, got)
			}
		})
	}
}

func TestWithEndUserID_NonPositiveIgnored(t *testing.T) {
	t.Setenv(HostsEnv, "gw.manifold.internal")
	ctx := WithEndUserID(context.Background(), 0)
	ctx = WithEndUserID(ctx, -5)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://gw.manifold.internal/v1/messages", nil)
	if err != nil {
		t.Fatal(err)
	}
	Apply(req)
	if got := req.Header.Get(EndUserHeader); got != "" {
		t.Fatalf("expected empty %s, got %q", EndUserHeader, got)
	}
}
