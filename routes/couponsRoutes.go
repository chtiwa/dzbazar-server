package routes

import (
	"time"

	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func CouponsRoutes(router *gin.Engine) {
	adminCoupons := router.Group("/v1/shops/:shopId/coupons")
	{
		adminCoupons.GET("", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), controllers.GetCouponsByShop)
		adminCoupons.POST("", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("coupons.create"), middleware.RequireFeatureEnabled("coupons_enabled"), controllers.CreateCoupon)
		adminCoupons.PATCH("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("coupons.edit"), controllers.UpdateCoupon)
		adminCoupons.DELETE("/bulk", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("coupons.delete"), controllers.BulkDeleteCoupons)
		adminCoupons.DELETE("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("coupons.delete"), controllers.DeleteCoupon)
	}

	router.POST("/v1/shops/:shopId/coupons/validate", middleware.RateLimitByIPShop("coupon-validate", 20, time.Minute), controllers.ValidateCouponPublic)
	router.GET("/v1/shops/:shopId/coupons/available", middleware.RateLimitByIP("coupon-available", 60, time.Minute), controllers.CouponAvailableForProduct)
}
