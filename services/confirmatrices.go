package services

import (
	"log"
	"time"

	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/chtiwa/dzbazar-server/utils"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// EligibleConfirmatrices returns the confirmation-role shop members scoped to
// at least one of productIDs (union, not intersection — an order touching
// several products is eligible for anyone covering any one of them). A
// member with NO confirmatrice_products rows covers every product (a freshly
// added confirmatrice must receive orders before an owner scopes her — the old
// "no rows = never eligible" silently left every order unassigned); once any
// rows exist, scope is an allow-list. A member with active=false (out sick, on
// leave) is skipped even if otherwise scoped — she stays in the round-robin
// pool the moment she's flipped back on, nothing else to reconfigure.
func EligibleConfirmatrices(tx *gorm.DB, shopID uuid.UUID, productIDs []uuid.UUID) ([]models.ShopMember, error) {
	var members []models.ShopMember
	if len(productIDs) == 0 {
		return members, nil
	}
	err := tx.
		Distinct("shop_members.*").
		Joins("LEFT JOIN confirmatrice_products cp ON cp.shop_member_id = shop_members.id").
		Where("shop_members.shop_id = ? AND shop_members.role = ? AND shop_members.active = ? AND (cp.product_id IN ? OR cp.shop_member_id IS NULL)", shopID, "confirmation", true, productIDs).
		Order("shop_members.id ASC").
		Find(&members).Error
	return members, err
}

// AutoAssignOrder picks a confirmatrice via strict round-robin among those
// eligible for the order's products and stamps the assignment. Best-effort:
// no eligible confirmatrice just leaves the order unassigned for an admin to
// assign manually — it must never fail the checkout it's called from.
//
// ponytail: one shop-level cursor gives rough fairness across a changing
// eligible set; upgrade to per-product cursors only if rotation skew is
// actually reported.
func AutoAssignOrder(tx *gorm.DB, shopID uuid.UUID, order *models.Order) error {
	var enabled bool
	if err := tx.Model(&models.Shop{}).Where("id = ?", shopID).Select("auto_assign_enabled").Scan(&enabled).Error; err != nil || !enabled {
		return err
	}

	productIDs := make([]uuid.UUID, 0, len(order.Items))
	seen := make(map[uuid.UUID]bool, len(order.Items))
	for _, item := range order.Items {
		if !seen[item.ProductID] {
			seen[item.ProductID] = true
			productIDs = append(productIDs, item.ProductID)
		}
	}

	eligible, err := EligibleConfirmatrices(tx, shopID, productIDs)
	if err != nil || len(eligible) == 0 {
		return err
	}

	var cursor int64
	if err := tx.Raw(
		"UPDATE shops SET confirmatrice_cursor = confirmatrice_cursor + 1 WHERE id = ? RETURNING confirmatrice_cursor",
		shopID,
	).Scan(&cursor).Error; err != nil {
		return err
	}

	chosen := eligible[(cursor-1)%int64(len(eligible))]
	now := time.Now()
	order.AssignedMemberID = &chosen.ID
	order.AssignedAt = &now

	return tx.Model(&models.Order{}).
		Where("id = ?", order.ID).
		Updates(map[string]any{"assigned_member_id": chosen.ID, "assigned_at": now}).Error
}

// AssignOrder is the manual assign/reassign/clear path. memberID nil clears
// the assignment. A non-nil memberID must resolve to a confirmation-role
// member of the same shop, or the order.
func AssignOrder(shopID, orderID uuid.UUID, memberID *uuid.UUID) error {
	updates := map[string]any{"assigned_member_id": nil, "assigned_at": nil}

	if memberID != nil {
		var member models.ShopMember
		if err := initializers.DB.
			Where("id = ? AND shop_id = ? AND role = ?", *memberID, shopID, "confirmation").
			First(&member).Error; err != nil {
			return err
		}
		updates["assigned_member_id"] = *memberID
		updates["assigned_at"] = time.Now()
	}

	result := initializers.DB.Model(&models.Order{}).
		Where("id = ? AND shop_id = ?", orderID, shopID).
		Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return nil
}

// BulkAssignOrders assigns/reassigns/clears a batch of orders in one shot —
// same rules as AssignOrder (memberID nil clears, non-nil must be a
// confirmation-role member of the shop). Returns how many orders matched.
func BulkAssignOrders(shopID uuid.UUID, orderIDs []uuid.UUID, memberID *uuid.UUID) (int64, error) {
	if len(orderIDs) == 0 {
		return 0, nil
	}

	updates := map[string]any{"assigned_member_id": nil, "assigned_at": nil}

	if memberID != nil {
		var member models.ShopMember
		if err := initializers.DB.
			Where("id = ? AND shop_id = ? AND role = ?", *memberID, shopID, "confirmation").
			First(&member).Error; err != nil {
			return 0, err
		}
		updates["assigned_member_id"] = *memberID
		updates["assigned_at"] = time.Now()
	}

	result := initializers.DB.Model(&models.Order{}).
		Where("id IN ? AND shop_id = ?", orderIDs, shopID).
		Updates(updates)
	return result.RowsAffected, result.Error
}

// ConfirmatriceRate is one shop member's confirmation/delivery tally over an
// optional date window. Includes all roles (owner, moderator, confirmation);
// counts orders where this member is the actor on any status-change audit entry,
// not just orders formally assigned to them.
type ConfirmatriceRate struct {
	MemberID      uuid.UUID `json:"memberId"`
	Role          string    `json:"role"`
	FirstName     string    `json:"firstName"`
	LastName      string    `json:"lastName"`
	Email         string    `json:"email"`
	Total         int64     `json:"total"`
	Confirmed     int64     `json:"confirmed"`
	Delivered     int64     `json:"delivered"`
	Returned      int64     `json:"returned"`
	Rate          *float64  `json:"rate"`
	DeliveredRate *float64  `json:"deliveredRate"`

	UserID            uuid.UUID `json:"-"`
	AvgConfirmSeconds *float64  `json:"avgConfirmSeconds" gorm:"-"`
}

// ConfirmationRates returns the per shop member (all roles) report over the
// orders this member acted upon (audit-log actor on any status change). Both
// rates are the *resolved* ones, same definitions as the dashboard:
//   - Rate          = confirmed / resolved (left "En attente", or was confirmed)
//   - DeliveredRate = Livré / (Livré + Retour) among the orders they confirmed
// Delivered/returned read the live orders.status: carrier syncs bypass LogAudit.
func ConfirmationRates(shopID uuid.UUID, from, to *time.Time) ([]ConfirmatriceRate, error) {
	// Shop/date scope lives in the orders JOIN's ON clause (not WHERE) so a
	// member with zero touched orders still gets a row via the LEFT JOINs.
	ordersJoin := "LEFT JOIN orders o ON o.id = al.target_id AND o.shop_id = ? AND o.deleted_at IS NULL AND o.is_hidden = false AND o.status <> 'Abandonné'"
	ordersArgs := []any{shopID}
	if from != nil {
		ordersJoin += " AND o.created_at >= ?"
		ordersArgs = append(ordersArgs, *from)
	}
	if to != nil {
		ordersJoin += " AND o.created_at < ?"
		ordersArgs = append(ordersArgs, *to)
	}

	var rows []ConfirmatriceRate
	err := initializers.DB.
		Table("shop_members sm").
		Joins("JOIN users u ON u.id = sm.user_id").
		// actor_id is the User ID (see utils.LogAudit), not shop_member_id — join on user_id.
		Joins("LEFT JOIN audit_logs al ON al.actor_id = sm.user_id AND al.target_type = 'Order' AND al.action = 'order.status_changed'").
		Joins(ordersJoin, ordersArgs...).
		Where("sm.shop_id = ?", shopID).
		Select(`sm.id AS member_id, sm.user_id, sm.role AS role, u.first_name, u.last_name, u.email,
			COUNT(DISTINCT o.id) FILTER (WHERE o.status <> 'En attente' OR al.metadata::json->>'to' = 'Confirmé') AS total,
			COUNT(DISTINCT o.id) FILTER (WHERE al.metadata::json->>'to' = 'Confirmé') AS confirmed,
			COUNT(DISTINCT o.id) FILTER (WHERE al.metadata::json->>'to' = 'Confirmé' AND o.status = 'Livré') AS delivered,
			COUNT(DISTINCT o.id) FILTER (WHERE al.metadata::json->>'to' = 'Confirmé' AND o.status = 'Retour') AS returned`).
		Group("sm.id, sm.user_id, sm.role, u.first_name, u.last_name, u.email").
		Order("confirmed DESC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	avg, err := avgConfirmSeconds(shopID, from, to)
	if err != nil {
		return nil, err
	}

	for i := range rows {
		if secs, ok := avg[rows[i].UserID]; ok {
			rows[i].AvgConfirmSeconds = &secs
		}
		if rows[i].Total > 0 {
			rate := float64(rows[i].Confirmed) * 100 / float64(rows[i].Total)
			rows[i].Rate = &rate
		}
		if done := rows[i].Delivered + rows[i].Returned; done > 0 {
			dr := float64(rows[i].Delivered) * 100 / float64(done)
			rows[i].DeliveredRate = &dr
		}
	}
	return rows, nil
}

// avgConfirmSeconds returns, per acting user, the mean time from order creation
// (when it enters "En attente") to its first move to "Confirmé" or "Expedié".
// Only that first move counts, credited to whoever made it. Separate from the
// rates query: its one-row-per-status-change join would skew an AVG.
func avgConfirmSeconds(shopID uuid.UUID, from, to *time.Time) (map[uuid.UUID]float64, error) {
	where := "o.shop_id = ? AND o.deleted_at IS NULL AND o.is_hidden = false AND o.status <> 'Abandonné'"
	args := []any{shopID}
	if from != nil {
		where += " AND o.created_at >= ?"
		args = append(args, *from)
	}
	if to != nil {
		where += " AND o.created_at < ?"
		args = append(args, *to)
	}

	var rows []struct {
		ActorID uuid.UUID
		Seconds float64
	}
	// System moves (carrier sync) have no actor: they can be an order's first
	// move, and then nobody is credited — so filter actors in the outer query.
	err := initializers.DB.Raw(`SELECT actor_id, AVG(secs) AS seconds FROM (
			SELECT DISTINCT ON (al.target_id) al.actor_id, EXTRACT(EPOCH FROM al.created_at - o.created_at) AS secs
			FROM orders o
			JOIN audit_logs al ON al.target_id = o.id AND al.target_type = 'Order' AND al.action = 'order.status_changed'
				AND al.metadata::json->>'to' IN ('Confirmé', 'Expedié')
			WHERE `+where+`
			ORDER BY al.target_id, al.created_at
		) first_moves
		WHERE actor_id IS NOT NULL
		GROUP BY actor_id`, args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	avg := make(map[uuid.UUID]float64, len(rows))
	for _, r := range rows {
		avg[r.ActorID] = r.Seconds
	}
	return avg, nil
}

// algiers is a fixed UTC+1 zone: Algeria has no DST, and a fixed zone avoids
// depending on tzdata being present in the container image.
var algiers = time.FixedZone("Africa/Algiers", 3600)

// ReassignStaleOrders moves orders still "En attente" past each shop's
// reassign_after_minutes to the next eligible confirmatrice (never the current
// one), resetting assigned_at so the clock restarts. Shops with a time window
// are only swept while inside it, and the clock never counts time before the
// window opened today — otherwise every overnight order would flip the moment
// the window opens. Returns how many orders moved.
func ReassignStaleOrders(now time.Time) (int, error) {
	var shops []models.Shop
	if err := initializers.DB.
		Select("id", "reassign_after_minutes", "reassign_window_enabled", "reassign_window_start", "reassign_window_end").
		Where("reassign_after_minutes > 0").
		Find(&shops).Error; err != nil {
		return 0, err
	}

	local := now.In(algiers)
	moved := 0
	for _, shop := range shops {
		cutoff := now.Add(-time.Duration(shop.ReassignAfterMinutes) * time.Minute)
		if shop.ReassignWindowEnabled {
			h := local.Hour()
			if h < shop.ReassignWindowStart || h >= shop.ReassignWindowEnd {
				continue
			}
			open := time.Date(local.Year(), local.Month(), local.Day(), shop.ReassignWindowStart, 0, 0, 0, algiers)
			if open.After(cutoff) {
				cutoff = open
			}
		}

		var orders []models.Order
		if err := initializers.DB.Preload("Items").
			Where("shop_id = ? AND status = ? AND is_hidden = ? AND assigned_member_id IS NOT NULL AND assigned_at < ?",
				shop.ID, "En attente", false, cutoff).
			Limit(200).Find(&orders).Error; err != nil {
			return moved, err
		}

		for i := range orders {
			o := &orders[i]
			ids := make([]uuid.UUID, 0, len(o.Items))
			for _, it := range o.Items {
				ids = append(ids, it.ProductID)
			}
			eligible, err := EligibleConfirmatrices(initializers.DB, shop.ID, ids)
			if err != nil {
				return moved, err
			}
			others := eligible[:0]
			for _, m := range eligible {
				if m.ID != *o.AssignedMemberID {
					others = append(others, m)
				}
			}
			if len(others) == 0 {
				continue
			}
			var cursor int64
			if err := initializers.DB.Raw(
				"UPDATE shops SET confirmatrice_cursor = confirmatrice_cursor + 1 WHERE id = ? RETURNING confirmatrice_cursor",
				shop.ID).Scan(&cursor).Error; err != nil {
				return moved, err
			}
			chosen := others[(cursor-1)%int64(len(others))]
			// status guard in WHERE: skip if she confirmed between the read and now.
			res := initializers.DB.Model(&models.Order{}).
				Where("id = ? AND status = ? AND assigned_member_id = ?", o.ID, "En attente", *o.AssignedMemberID).
				Updates(map[string]any{"assigned_member_id": chosen.ID, "assigned_at": now})
			if res.Error != nil {
				return moved, res.Error
			}
			if res.RowsAffected > 0 {
				moved++
				utils.LogAuditSystem("order.auto_reassigned", "Order", &o.ID,
					map[string]any{"from": o.AssignedMemberID.String(), "to": chosen.ID.String()})
			}
		}
	}
	return moved, nil
}

// StartReassignSweep runs ReassignStaleOrders every minute, fleet-locked so
// only one replica sweeps per tick.
func StartReassignSweep() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for range ticker.C {
		if !utils.TryAcquireTickLock("lock:reassign-sweep", 50*time.Second) {
			continue
		}
		if n, err := ReassignStaleOrders(time.Now()); err != nil {
			log.Printf("reassign sweep: %v", err)
		} else if n > 0 {
			log.Printf("reassign sweep: moved %d orders", n)
		}
	}
}
