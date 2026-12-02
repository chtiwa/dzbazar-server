package realtime

import (
	"fmt"
	"net/http"
	"time"

	"github.com/chtiwa/dzbazar-server/middleware"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{
	// Same allowlist as HTTP CORS — without this, any website can open an
	// authenticated dashboard websocket using a logged-in victim's cookies.
	CheckOrigin: func(r *http.Request) bool {
		return middleware.IsAllowedOrigin(r.Header.Get("Origin"))
	},
}

func WebSocketHandler(c *gin.Context) {
	shopID := c.Query("shopId")
	if shopID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Missing shopId"})
		return
	}

	userVal, ok := c.Get("user")
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return
	}
	user, ok := userVal.(models.User)
	if !ok {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "Authentication required"})
		return
	}

	member, hasAccess := middleware.GetShopMembership(user.ID, shopID)
	if !hasAccess {
		c.JSON(http.StatusForbidden, gin.H{"error": "You do not have permission to access this store workspace"})
		return
	}

	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		fmt.Println("websocket upgrade error:", err)
		return
	}

	const readWait = 60 * time.Second
	conn.SetReadDeadline(time.Now().Add(readWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(readWait))
	})
	RegisterClient(conn, shopID, user.ID.String(), member.ID.String(), member.Role)

	// Dashboards are receive-only; this loop exists solely to detect
	// disconnects (a client-sent payload would otherwise be discarded by
	// ReadJSON's caller doing nothing with it, but we don't echo it back
	// into Broadcast — that would let any connected client inject fake
	// events to every other dashboard on its shop).
	for {
		var msg Message
		if err := conn.ReadJSON(&msg); err != nil {
			UnregisterClient(conn)
			break
		}
	}
}
