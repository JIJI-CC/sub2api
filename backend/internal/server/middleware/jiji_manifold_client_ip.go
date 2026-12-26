package middleware

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/manifoldip"

	"github.com/gin-gonic/gin"
)

// ManifoldClientIP 须注册在 SessionBindingContext 之后：它设置了转发 IP 的解析方式。
func ManifoldClientIP() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(manifoldip.WithClientIP(c.Request.Context(), ip.GetClientIP(c)))
		c.Next()
	}
}
