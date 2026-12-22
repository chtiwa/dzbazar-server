package routes

import (
	"time"

	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func LandingPagesRoutes(router *gin.Engine) {
	adminShop := router.Group("/v1/shops")
	{
		adminLandingPages := adminShop.Group("/:shopId/landing-pages")
		{
			adminLandingPages.POST("", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("landing_pages.create"), controllers.CreateLandingPageByShop)
			adminLandingPages.GET("", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), controllers.GetLandingPagesByShop)
			adminLandingPages.GET("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), controllers.GetLandingPageByShop)

			adminLandingPages.PATCH("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("landing_pages.edit"), controllers.UpdateLandingPageByShop)
			adminLandingPages.DELETE("/bulk", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("landing_pages.delete"), controllers.BulkDeleteLandingPagesByShop)
			adminLandingPages.DELETE("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("landing_pages.delete"), controllers.DeleteLandingPageByShop)
		}
	}

	publicLandingPages := adminShop.Group("/landing-pages")
	{
		publicLandingPages.GET("/:id", middleware.RateLimitByIP("landing-page-public", 600, time.Minute), controllers.IndexLandingPage)
	}
}
