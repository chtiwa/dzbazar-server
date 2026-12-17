package routes

import (
	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func LeopardRoutes(router *gin.Engine) {
	g := router.Group("/v1/shops/:shopId/leopard")
	g.Use(middleware.RequireAuthentication)
	{
		g.GET("/orders", middleware.RequireShopAccess(), middleware.RequireShopPermission("orders.track"), middleware.RequirePlanFeature("tracking"), controllers.GetLeopardOrders)
		g.POST("/orders", middleware.RequireShopAccess(), middleware.RequireShopPermission("orders.ship"), controllers.CreateLeopardOrder)
		g.POST("/orders/bulk", middleware.RequireShopAccess(), middleware.RequireShopPermission("orders.ship"), controllers.BulkCreateLeopardOrders)
	}
}
