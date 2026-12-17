package controllers

import (
	"github.com/chtiwa/dzbazar-server/initializers"
	"github.com/chtiwa/dzbazar-server/models"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// Leopard Express now runs on the same platform as ZR Express (same API shape,
// different host — see leopardBaseURL in zrController.go), so it reuses the ZR
// ship/bulk/tracking handlers. Only the integration lookup differs.

// findLeopardIntegration loads the shop's Leopard credentials and decrypts
// Token/MerchantID in place. Token = API key, MerchantID = tenant ID.
func findLeopardIntegration(shopID uuid.UUID) (*models.DeliveryCompany, error) {
	var integration models.DeliveryCompany
	err := initializers.DB.
		Preload("AvailableDeliveryCompany").
		Joins("JOIN available_delivery_companies adc ON adc.id = delivery_companies.available_delivery_company_id").
		Where("delivery_companies.shop_id = ? AND LOWER(adc.name) LIKE ?", shopID, "%leopard%").
		First(&integration).Error
	if err != nil {
		return nil, err
	}
	if err := decryptDeliveryCompanyCredentials(&integration); err != nil {
		return nil, err
	}
	return &integration, nil
}

// CreateLeopardOrder ships one shop order to Leopard Express.
func CreateLeopardOrder(c *gin.Context) {
	createCarrierOrder(c, findLeopardIntegration, "Leopard Express")
}

// BulkCreateLeopardOrders ships several shop orders to Leopard Express.
func BulkCreateLeopardOrders(c *gin.Context) {
	bulkCreateCarrierOrders(c, findLeopardIntegration, "Leopard Express")
}

// GetLeopardOrders proxies Leopard Express's parcel search (tracking list).
func GetLeopardOrders(c *gin.Context) {
	getCarrierOrders(c, findLeopardIntegration, "Leopard Express")
}
