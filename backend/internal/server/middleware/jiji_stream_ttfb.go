package middleware

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/streamttfb"

	"github.com/gin-gonic/gin"
)

// StreamTTFB 为每个入站请求挂载流式首字节（TTFB）追踪器。
func StreamTTFB() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = c.Request.WithContext(streamttfb.WithTracker(c.Request.Context()))
		c.Next()
	}
}
