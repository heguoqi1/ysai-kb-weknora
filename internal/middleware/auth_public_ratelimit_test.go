package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// runLimited sends n requests from one client IP through mw and reports how
// many were let through and how many were refused.
func runLimited(mw gin.HandlerFunc, n int) (allowed, refused int) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Take the client IP from the connection so the test does not depend on
	// the deployment's trusted-proxy setting.
	_ = r.SetTrustedProxies(nil)
	r.Use(func(c *gin.Context) {
		c.Next()
		if len(c.Errors) > 0 {
			c.Status(http.StatusTooManyRequests)
		}
	})
	r.GET("/x", mw, func(c *gin.Context) { c.Status(http.StatusOK) })

	for i := 0; i < n; i++ {
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.RemoteAddr = "10.1.2.3:1234"
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		switch w.Code {
		case http.StatusOK:
			allowed++
		case http.StatusTooManyRequests:
			refused++
		}
	}
	return allowed, refused
}

// TestWeComAuthRateLimitHasItsOwnBudget: the WeCom login routes must not
// share the share-link budget, so invite-token brute force and an admin
// logging in from the same NAT cannot starve each other.
func TestWeComAuthRateLimitHasItsOwnBudget(t *testing.T) {
	allowed, refused := runLimited(PublicAuthRateLimit(), publicAuthRateLimitMax+1)
	if allowed != publicAuthRateLimitMax || refused != 1 {
		t.Fatalf("share-link limiter: allowed=%d refused=%d, want %d and 1",
			allowed, refused, publicAuthRateLimitMax)
	}

	// The share-link budget is exhausted; the WeCom budget is untouched.
	allowed, refused = runLimited(WeComAuthRateLimit(), wecomAuthRateLimitMax+1)
	if allowed != wecomAuthRateLimitMax || refused != 1 {
		t.Fatalf("wecom limiter: allowed=%d refused=%d, want %d and 1",
			allowed, refused, wecomAuthRateLimitMax)
	}
}
