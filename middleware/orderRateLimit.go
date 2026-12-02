package middleware

import (
	"fmt"
	"net/http"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/gin-gonic/gin"
)

const (
	ipOrderWindow = time.Hour
	// Hard cap per IP+shop. High on purpose: shared CGNAT mobile IPs carry many real buyers,
	// so this only stops scripts. Nothing below it hides or untracks an order.
	ipOrderMax = 100
)

// OrderIPRateLimit rejects (429) order requests from an IP exceeding ipOrderMax
// submissions per shop within the past hour. Redis failure fails open.
func OrderIPRateLimit() gin.HandlerFunc {
	return func(c *gin.Context) {
		if IsStaffOrder(c) {
			c.Next()
			return
		}

		key := fmt.Sprintf("ratelimit:order:ip:%s:%s", c.Param("shopId"), c.ClientIP())

		count, err := initializers.RClient.Incr(initializers.Ctx, key).Result()
		if err != nil {
			c.Next()
			return
		}
		if count == 1 {
			initializers.RClient.Expire(initializers.Ctx, key, ipOrderWindow)
		}
		if count > ipOrderMax {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"success": false,
				"message": "Too many orders from this network, please try again later",
			})
			return
		}
		c.Next()
	}
}
