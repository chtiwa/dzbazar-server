package routes

import (
	"time"

	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func ToolsRoutes(router *gin.Engine) {
	shop := router.Group("/v1/shops/:shopId/tools")
	{
		shop.POST("/compress-image",
			middleware.RequireAuthentication,
			middleware.RequireShopAccess(),
			middleware.RequireShopPermission("image_compressor.use"),
			middleware.RateLimitByShop("image-compressor", 60, time.Minute),
			controllers.CompressImageTool,
		)
		shop.POST("/ad-text",
			middleware.RequireAuthentication,
			middleware.RequireShopAccess(),
			middleware.RequireShopPermission("ad_text.use"),
			middleware.RateLimitByShop("ad-text", 10, time.Minute),
			controllers.GenerateAdTextTool,
		)
	}
}
