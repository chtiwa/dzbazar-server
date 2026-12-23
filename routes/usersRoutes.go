package routes

import (
	"time"

	"github.com/chtiwa/dzbazar-server/controllers"
	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/gin-gonic/gin"
)

func UsersRoutes(router *gin.Engine) {
	users := router.Group("/v1/users")
	{
		users.POST("/login", middleware.RateLimitByIP("login", 100, 15*time.Minute), controllers.Login)
		users.POST("/signup", middleware.RateLimitByIP("signup", 5, time.Hour), controllers.SignUp)
		users.POST("/google", middleware.RateLimitByIP("google-auth", 30, 15*time.Minute), controllers.GoogleAuth)
		users.GET("/logout", controllers.Logout)
		users.POST("/verify-otp", middleware.RateLimitByIP("verify-otp", 10, 15*time.Minute), controllers.VerifyUser)
		users.POST("/forgot-password", middleware.RateLimitByIP("forgot-password", 5, time.Hour), controllers.ForgotPassword)
		users.POST("/resend-otp", middleware.RateLimitByIP("resend-otp", 5, time.Hour), controllers.ResendOTP)
		users.POST("/reset-password", middleware.RateLimitByIP("reset-password", 10, 15*time.Minute), controllers.ResetPassword)

		users.POST("/phone", middleware.RequireAuthentication, controllers.SetMyPhone)
		users.GET("/validate", middleware.RequireAuthentication, controllers.Validate)
		users.GET("/verify", middleware.RequireAuthentication)
	}

	// Every action resolved for the caller (role default + per-member override).
	router.GET("/v1/shops/:shopId/me/permissions", middleware.RequireAuthentication, middleware.RequireShopAccess(), controllers.GetMyPermissions)

	// separate prefix: "/users/invites" would collide with "/users/:id"
	router.GET("/v1/shops/:shopId/invites", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("users.view"), controllers.ListShopInvites)
	router.DELETE("/v1/shops/:shopId/invites/:inviteId", middleware.RequireAuthentication, middleware.RequireShopAccess(), middleware.RequireShopPermission("users.delete"), controllers.RevokeShopInvite)

	shopUsers := router.Group("/v1/shops/:shopId/users")
	shopUsers.Use(middleware.RequireAuthentication)
	{
		// Any shop member can view their own record (IndexUserByShop enforces self-or-owner).
		shopUsers.GET("/:id", middleware.RequireShopAccess(), controllers.IndexUserByShop)

		// each independently gated so overrides can grant/deny per action
		manageable := shopUsers.Group("")
		manageable.Use(middleware.RequireShopAccess())
		{
			manageable.GET("", middleware.RequireShopPermission("users.view"), controllers.GetUsersByShop)
			manageable.POST("", middleware.RateLimitByShop("create-user", 20, time.Hour), middleware.RequireShopPermission("users.create"), controllers.CreateUserByShop)
			manageable.PATCH("/:id", middleware.RequireShopPermission("users.edit"), controllers.UpdateUserByShop)
			manageable.DELETE("/:id", middleware.RequireShopPermission("users.delete"), controllers.DeleteUserByShop)

			manageable.GET("/:id/confirmatrice-products", middleware.RequireShopPermission("users.view"), controllers.GetConfirmatriceProducts)
			manageable.PUT("/:id/confirmatrice-products", middleware.RequireShopPermission("users.edit"), controllers.SetConfirmatriceProducts)
		}

		// only owner can manage per-member permission overrides
		permissions := shopUsers.Group("/:id/permissions")
		permissions.Use(middleware.RequireShopAccess("owner"))
		{
			permissions.GET("", controllers.GetMemberPermissions)
			permissions.PUT("/:action", controllers.SetMemberPermission)
			permissions.DELETE("/:action", controllers.DeleteMemberPermission)
		}
	}
}
