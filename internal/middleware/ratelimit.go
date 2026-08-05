package middleware

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type ipBucket struct {
	count       int
	windowStart time.Time
}

// IPRateLimiter is a simple fixed-window per-IP rate limiter.
type IPRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*ipBucket
	max     int
	window  time.Duration
}

func NewIPRateLimiter(max int, window time.Duration) *IPRateLimiter {
	return &IPRateLimiter{
		buckets: make(map[string]*ipBucket),
		max:     max,
		window:  window,
	}
}

func (r *IPRateLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := c.ClientIP()

		r.mu.Lock()
		b, ok := r.buckets[ip]
		now := time.Now()
		if !ok || now.Sub(b.windowStart) >= r.window {
			r.buckets[ip] = &ipBucket{count: 1, windowStart: now}
			r.mu.Unlock()
			c.Next()
			return
		}
		if b.count >= r.max {
			r.mu.Unlock()
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "terlalu banyak percobaan, coba lagi dalam 1 menit",
			})
			return
		}
		b.count++
		r.mu.Unlock()
		c.Next()
	}
}
