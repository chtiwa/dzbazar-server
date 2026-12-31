package utils

import (
	"fmt"
	"html"
	"log"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/resendlabs/resend-go"
)

// OrderEmailItem is one line item on the order confirmation email: a product
// + variant + quantity, priced at the unit price actually charged (which,
// for an offer/quantity-package item, is the package's per-unit price, not
// the plain combination price — see services.PricedOrderItem).
type OrderEmailItem struct {
	ProductName string
	Variant     string
	Quantity    uint
	UnitPrice   float64
	LineTotal   float64
}

// orderEmailSubject reads shop, product, customer. Phone + timestamp stay at the
// end so Gmail never threads two orders together.
func orderEmailSubject(shopName string, items []OrderEmailItem, fullName, phoneNumber string, unix int64) string {
	var names []string
	seen := map[string]bool{}
	for _, item := range items {
		if item.ProductName != "" && !seen[item.ProductName] {
			seen[item.ProductName] = true
			names = append(names, item.ProductName)
		}
	}
	product := "Commande"
	if len(names) > 0 {
		product = names[0]
		if len(names) > 1 {
			product = fmt.Sprintf("%s +%d", product, len(names)-1)
		}
	}
	return fmt.Sprintf("%s – %s – %s – %s – %d", shopName, product, fullName, phoneNumber, unix)
}

func SendOrderEmail(
	shopName string,
	recipients []string,
	fullName, phoneNumber, state, city, platform, shippingMethod string,
	items []OrderEmailItem,
	shippingPrice, totalPrice float64,
) error {
	if len(recipients) == 0 {
		return nil
	}

	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	if client == nil {
		return fmt.Errorf("failed to initialize Resend client")
	}

	// merchant/customer-controlled strings go into HTML sent from the platform domain
	esc := html.EscapeString
	var itemsRows strings.Builder
	for _, item := range items {
		variant := item.Variant
		if variant == "" {
			variant = "Standard"
		}
		itemsRows.WriteString(fmt.Sprintf(`
		<tr>
			<td style="padding:6px;border-bottom:1px solid #eee;">%s</td>
			<td style="padding:6px;border-bottom:1px solid #eee;">%s</td>
			<td style="padding:6px;border-bottom:1px solid #eee;text-align:center;">%d</td>
			<td style="padding:6px;border-bottom:1px solid #eee;text-align:right;">%.2f DA</td>
			<td style="padding:6px;border-bottom:1px solid #eee;text-align:right;">%.2f DA</td>
		</tr>`, esc(item.ProductName), esc(variant), item.Quantity, item.UnitPrice, item.LineTotal))
	}

	// HTML body
	htmlContent := fmt.Sprintf(`
	<!DOCTYPE html>
	<html lang="fr">
	<head>
	<meta charset="UTF-8">
	<title>Nouvelle Commande - %s</title>
	<style>
		body { font-family: Arial, sans-serif; background-color: #f4f4f4; padding: 20px; }
		.container { max-width: 600px; margin: auto; background: #ffffff; padding: 20px; border-radius: 8px; }
		.header { background: #007bff; color: white; text-align: center; padding: 15px; font-size: 22px; font-weight: bold; border-radius: 8px 8px 0 0; }
		.order-details { padding: 20px; font-size: 16px; line-height: 1.5; color: #333; }
		.order-details p { margin: 8px 0; }
		table { width: 100%%; border-collapse: collapse; margin-top: 10px; font-size: 14px; }
		th { text-align: left; padding: 6px; border-bottom: 2px solid #333; }
		.footer { text-align: center; font-size: 14px; color: #666; margin-top: 20px; }
	</style>
	</head>
	<body>
	<div class="container">
		<div class="header">Nouvelle Commande Reçue (%s)</div>
		<div class="order-details">
		<table>
			<thead>
			<tr><th>Produit</th><th>Variant</th><th>Qté</th><th>Prix unitaire</th><th>Total</th></tr>
			</thead>
			<tbody>%s</tbody>
		</table>
		<p><strong>Nom:</strong> %s</p>
		<p><strong>Téléphone:</strong> %s</p>
		<p><strong>Wilaya:</strong> %s</p>
		<p><strong>Commune:</strong> %s</p>
		<p><strong>Plateforme:</strong> %s</p>
		<p><strong>Méthode de livraison:</strong> %s</p>
		<p><strong>Frais de livraison:</strong> %.2f DA</p>
		<p><strong>Prix total:</strong> %.2f DA</p>
		</div>
		<div class="footer">
		Cet email a été envoyé automatiquement par %s.
		</div>
	</div>
	</body>
	</html>`,
		shopName, shopName,
		itemsRows.String(), fullName, phoneNumber, state, city, platform, shippingMethod, shippingPrice, totalPrice,
		shopName)

	// Build the email request
	params := &resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      recipients,
		Subject: orderEmailSubject(shopName, items, fullName, phoneNumber, time.Now().Unix()),
		Html:    htmlContent,
		Headers: map[string]string{
			"Message-ID": fmt.Sprintf("<%d-%s@dzbazar>", time.Now().UnixNano(), uuid.New().String()),
		},
	}

	// Send the email
	resp, err := client.Emails.Send(params)
	if err != nil {
		log.Printf("Resend error: %v\n", err)
		return fmt.Errorf("resend error: %v", err)
	}

	// Check for non-200 status (Resend doesn't return status codes directly, but we check response ID)
	if resp.Id == "" {
		log.Printf("Resend response error: empty response ID")
		return fmt.Errorf("resend error: failed to send email")
	}

	log.Printf("Email sent successfully: ID %s\n", resp.Id)
	return nil
}

func SendLowStockEmail(productName, variant string, quantity int) error {
	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	if client == nil {
		return fmt.Errorf("failed to initialize Resend client")
	}

	htmlContent := fmt.Sprintf(`
	<!DOCTYPE html>
	<html lang="fr">
	<head>
	<meta charset="UTF-8">
	<title>Alerte Stock Faible - DZ Bazar</title>
	<style>
		body { font-family: Arial, sans-serif; background-color: #f4f4f4; padding: 20px; }
		.container { max-width: 600px; margin: auto; background: #ffffff; padding: 20px; border-radius: 8px; }
		.header { background: #dc3545; color: white; text-align: center; padding: 15px; font-size: 22px; font-weight: bold; border-radius: 8px 8px 0 0; }
		.content { padding: 20px; font-size: 16px; line-height: 1.5; color: #333; }
		.content p { margin: 8px 0; }
		.footer { text-align: center; font-size: 14px; color: #666; margin-top: 20px; }
	</style>
	</head>
	<body>
	<div class="container">
		<div class="header">Alerte Stock Faible</div>
		<div class="content">
			<p><strong>Produit :</strong> %s</p>
			<p><strong>Variant :</strong> %s</p>
			<p><strong>Quantité restante :</strong> %d</p>
			<p>Le stock de ce produit est désormais inférieur à 10.</p>
			<p>Veuillez réapprovisionner ce produit dès que possible.</p>
		</div>
		<div class="footer">
			Cet email a été envoyé automatiquement par LK Parfumo.
		</div>
	</div>
	</body>
	</html>`,
		html.EscapeString(productName), html.EscapeString(variant), quantity)

	params := &resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      []string{"chtiwaa@gmail.com"},
		Cc:      []string{"lakhalzineddine12@gmail.com"},
		Subject: fmt.Sprintf("Alerte stock faible – %s – %s", productName, variant),
		Html:    htmlContent,
		Headers: map[string]string{
			"Message-ID": fmt.Sprintf("<%d-%s@dzbazar>", time.Now().UnixNano(), uuid.New().String()),
		},
	}

	resp, err := client.Emails.Send(params)
	if err != nil {
		log.Printf("Resend error: %v\n", err)
		return fmt.Errorf("resend error: %v", err)
	}

	if resp.Id == "" {
		log.Printf("Resend response error: empty response ID")
		return fmt.Errorf("resend error: failed to send email")
	}

	log.Printf("Low stock email sent successfully: ID %s\n", resp.Id)
	return nil
}

func SendPasswordResetEmail(email, otp string) error {
	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	if client == nil {
		return fmt.Errorf("failed to initialize Resend client")
	}

	htmlContent := fmt.Sprintf(`
	<!DOCTYPE html>
	<html lang="fr">
	<head>
	<meta charset="UTF-8">
	<title>Réinitialisation du mot de passe - LK Parfumo</title>
	<style>
		body { font-family: Arial, sans-serif; background-color: #f4f4f4; padding: 20px; }
		.container { max-width: 600px; margin: auto; background: #ffffff; padding: 20px; border-radius: 8px; text-align: center; }
		.header { background: #000000; color: white; padding: 15px; font-size: 22px; font-weight: bold; border-radius: 8px 8px 0 0; }
		.content { padding: 30px 20px; font-size: 16px; color: #333; }
		.otp { font-size: 32px; font-weight: bold; letter-spacing: 8px; margin: 20px 0; color: #000000; }
		.note { font-size: 14px; color: #666; margin-top: 20px; }
	</style>
	</head>
	<body>
		<div class="container">
			<div class="header">Réinitialisation du mot de passe</div>
			<div class="content">
				<p>Voici votre code de réinitialisation :</p>
				<div class="otp">%s</div>
				<p>Ce code expire dans 15 minutes.</p>
				<p class="note">Si vous n'avez pas demandé cette réinitialisation, ignorez cet email.</p>
			</div>
		</div>
	</body>
	</html>`, otp)

	params := &resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      []string{email},
		Subject: "Réinitialisation de votre mot de passe",
		Html:    htmlContent,
		Headers: map[string]string{
			"Message-ID": fmt.Sprintf("<%d-%s@dzbazar>", time.Now().UnixNano(), uuid.New().String()),
		},
	}

	resp, err := client.Emails.Send(params)
	if err != nil {
		log.Printf("Resend error: %v\n", err)
		return fmt.Errorf("resend error: %v", err)
	}

	if resp.Id == "" {
		return fmt.Errorf("resend error: failed to send email")
	}

	log.Printf("Password reset email sent successfully: ID %s\n", resp.Id)
	return nil
}

func SendOTPEmail(email, otp string) error {
	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	if client == nil {
		return fmt.Errorf("failed to initialize Resend client")
	}

	htmlContent := fmt.Sprintf(`
	<!DOCTYPE html>
	<html lang="fr">
	<head>
	<meta charset="UTF-8">
	<title>Code de vérification - DZ Bazar</title>
	<style>
		body {
			font-family: Arial, sans-serif;
			background-color: #f4f4f4;
			padding: 20px;
		}
		.container {
			max-width: 600px;
			margin: auto;
			background: #ffffff;
			padding: 20px;
			border-radius: 8px;
			text-align: center;
		}
		.header {
			background: #000000;
			color: white;
			padding: 15px;
			font-size: 22px;
			font-weight: bold;
			border-radius: 8px 8px 0 0;
		}
		.content {
			padding: 30px 20px;
			font-size: 16px;
			color: #333;
		}
		.otp {
			font-size: 32px;
			font-weight: bold;
			letter-spacing: 8px;
			margin: 20px 0;
			color: #000000;
		}
		.note {
			font-size: 14px;
			color: #666;
			margin-top: 20px;
		}
	</style>
	</head>
	<body>
		<div class="container">
			<div class="header">Vérification de votre email</div>
			<div class="content">
				<p>Voici votre code de vérification :</p>
				<div class="otp">%s</div>
				<p>Ce code expire dans 15 minutes.</p>
				<p class="note">Si vous n'avez pas demandé ce code, ignorez cet email.</p>
			</div>
		</div>
	</body>
	</html>`, otp)

	params := &resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      []string{email},
		Subject: "Votre code de vérification",
		Html:    htmlContent,
		Headers: map[string]string{
			"Message-ID": fmt.Sprintf("<%d-%s@dzbazar>", time.Now().UnixNano(), uuid.New().String()),
		},
	}

	resp, err := client.Emails.Send(params)
	if err != nil {
		log.Printf("Resend error: %v\n", err)
		return fmt.Errorf("resend error: %v", err)
	}

	if resp.Id == "" {
		log.Printf("Resend response error: empty response ID")
		return fmt.Errorf("resend error: failed to send email")
	}

	log.Printf("OTP email sent successfully: ID %s\n", resp.Id)
	return nil
}

func SendPlanExpiryEmail(email, shopName, planName string, expiresAt time.Time) error {
	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	if client == nil {
		return fmt.Errorf("failed to initialize Resend client")
	}

	htmlContent := fmt.Sprintf(`
	<!DOCTYPE html>
	<html lang="fr">
	<head>
	<meta charset="UTF-8">
	<title>Expiration de votre abonnement - DZ Bazar</title>
	<style>
		body { font-family: Arial, sans-serif; background-color: #f4f4f4; padding: 20px; }
		.container { max-width: 600px; margin: auto; background: #ffffff; padding: 20px; border-radius: 8px; text-align: center; }
		.header { background: #000000; color: white; padding: 15px; font-size: 22px; font-weight: bold; border-radius: 8px 8px 0 0; }
		.content { padding: 30px 20px; font-size: 16px; color: #333; text-align: left; }
		.content p { margin: 8px 0; }
		.footer { text-align: center; font-size: 14px; color: #666; margin-top: 20px; }
	</style>
	</head>
	<body>
		<div class="container">
			<div class="header">Expiration de votre abonnement</div>
			<div class="content">
				<p>Bonjour,</p>
				<p>Votre abonnement <strong>%s</strong> pour la boutique <strong>%s</strong> expire le <strong>%s</strong>, soit dans 3 jours.</p>
				<p>Contactez-nous pour renouveler votre abonnement.</p>
			</div>
			<div class="footer">
				Cet email a été envoyé automatiquement par LK Parfumo.
			</div>
		</div>
	</body>
	</html>`, html.EscapeString(planName), html.EscapeString(shopName), expiresAt.Format("02/01/2006"))

	params := &resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      []string{email},
		Subject: fmt.Sprintf("Votre abonnement %s expire bientôt – %s", planName, shopName),
		Html:    htmlContent,
		Headers: map[string]string{
			"Message-ID": fmt.Sprintf("<%d-%s@dzbazar>", time.Now().UnixNano(), uuid.New().String()),
		},
	}

	resp, err := client.Emails.Send(params)
	if err != nil {
		log.Printf("Resend error: %v\n", err)
		return fmt.Errorf("resend error: %v", err)
	}

	if resp.Id == "" {
		log.Printf("Resend response error: empty response ID")
		return fmt.Errorf("resend error: failed to send email")
	}

	log.Printf("Plan expiry email sent successfully: ID %s\n", resp.Id)
	return nil
}

// SendShopInviteEmail tells an existing account it was invited to a shop.
func SendShopInviteEmail(email, shopName, role string) error {
	client := resend.NewClient(os.Getenv("RESEND_API_KEY"))
	link := os.Getenv("ADMIN_URL")
	htmlContent := fmt.Sprintf(`<div style="font-family:Arial,sans-serif;max-width:560px;margin:auto;padding:24px">
<h2>Invitation à rejoindre %s</h2>
<p>Vous avez été invité(e) à rejoindre la boutique <b>%s</b> (rôle : %s).</p>
<p>Connectez-vous puis acceptez l'invitation depuis la page de sélection de boutique. Elle expire dans 7 jours.</p>
<p><a href="%s">%s</a></p></div>`,
		html.EscapeString(shopName), html.EscapeString(shopName), html.EscapeString(role), link, link)
	resp, err := client.Emails.Send(&resend.SendEmailRequest{
		From:    "DZ Bazar <contact@dzbazar.online>",
		To:      []string{email},
		Subject: "Invitation à rejoindre " + shopName,
		Html:    htmlContent,
	})
	if err != nil {
		return fmt.Errorf("resend error: %v", err)
	}
	if resp.Id == "" {
		return fmt.Errorf("resend error: failed to send email")
	}
	return nil
}
