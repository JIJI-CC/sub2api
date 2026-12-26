package repository

import (
	"errors"
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/pkg/manifoldip"
)

// httpClientWithManifoldRedirect 包装 CheckRedirect：
// Go 跟随重定向时会把自定义请求头复制到下一跳，不再经过 Do / DoWithTLS；
// 这里在执行原有跳转检查后对下一跳重新执行 manifoldip.Apply，
// 防止从 Manifold 重定向到白名单外的主机时把 X-Manifold-Client-IP / X-Manifold-End-User 带出去。
func httpClientWithManifoldRedirect(client *http.Client) *http.Client {
	if client == nil {
		return nil
	}
	clone := *client
	origCheck := clone.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if origCheck != nil {
			if err := origCheck(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		manifoldip.Apply(req)
		return nil
	}
	return &clone
}
