package routes

import (
	"time"

	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func AbandonedLeadsRoutes(router *gin.Engine) {
	leads := router.Group("/v1/shops/:shopId/abandoned-leads")
	{
		leads.POST("", middleware.RateLimitByIPShop("abandoned-lead", 30, time.Hour), controllers.CreateAbandonedLead)
		leads.GET("", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), middleware.RequirePlanFeature("abandoned"), controllers.GetAbandonedLeadsByShopID)
		leads.GET("/excel", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), middleware.RequirePlanFeature("abandoned"), middleware.RequireShopPermission("orders.export"), controllers.ExportAbandonedLeadsExcel)
		leads.PATCH("/:id/status", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), middleware.RequirePlanFeature("abandoned"), controllers.UpdateAbandonedLeadStatus)
		leads.GET("/:id/status-history", middleware.RequireAuthentication, middleware.RequireShopAccess("owner", "moderator"), middleware.RequirePlanFeature("abandoned"), middleware.RequireShopPermission("orders.status_history"), controllers.GetAbandonedLeadStatusHistory)
		leads.DELETE("/bulk", middleware.RequireAuthentication, middleware.RequireShopAccess("owner"), controllers.BulkDeleteAbandonedLeads)
		leads.DELETE("/:id", middleware.RequireAuthentication, middleware.RequireShopAccess("owner"), controllers.DeleteAbandonedLead)
	}
}
