package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func sendAuthMail(email, purpose, token, origin string) error {
	switch env("MAIL_PROVIDER", "mailpit") {
	case "mailpit":
		return sendLocalAuthMail(email, purpose, token, origin)
	case "gmail_api":
		return sendGmailAuthMail(email, purpose, token, origin)
	case "brevo":
		return sendBrevoAuthMail(email, purpose, token, origin)
	default:
		return errors.New("unsupported mail provider")
	}
}

// Local mail is deliberately restricted to Mailpit or loopback.
func sendLocalAuthMail(email, purpose, token, origin string) error {
	host := env("MAILPIT_HOST", "mailpit")
	if host != "mailpit" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return errors.New("mail host must be Mailpit or loopback")
	}
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || strings.ContainsAny(email, "\r\n") {
		return errors.New("invalid recipient")
	}
	port := env("MAILPIT_PORT", "1025")
	path, subject := "/verify-email", "Verify your Pocket Buddy email"
	if purpose == "reset" {
		path, subject = "/reset-password", "Reset your Pocket Buddy password"
	}
	// A fragment is not sent in HTTP requests or access logs.
	link := origin + path + "#token=" + token
	msg := []byte("From: Pocket Buddy <noreply@pocketbuddy.local>\r\nTo: " + email + "\r\nSubject: " + subject + "\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nOpen this link: " + link + "\r\nThis link expires in one hour.\r\n")
	addresses, err := net.LookupIP(host)
	if err != nil {
		return err
	}
	for _, ip := range addresses {
		if !ip.IsLoopback() && !ip.IsPrivate() {
			return errors.New("mail host must resolve to a local address")
		}
	}
	if len(addresses) == 0 {
		return errors.New("mail host has no address")
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(addresses[0].String(), port), 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if err = client.Mail("noreply@pocketbuddy.local"); err != nil {
		return err
	}
	if err = client.Rcpt(email); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	if _, err = writer.Write(msg); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// Gmail's HTTPS API works on Render Free, where SMTP ports are blocked.
func sendGmailAuthMail(email, purpose, token, origin string) error {
	if err := validateAuthMail(email, purpose, token, origin); err != nil {
		return err
	}
	clientID, clientSecret := strings.TrimSpace(env("GMAIL_CLIENT_ID", "")), strings.TrimSpace(env("GMAIL_CLIENT_SECRET", ""))
	refreshToken, sender := strings.TrimSpace(env("GMAIL_REFRESH_TOKEN", "")), strings.TrimSpace(env("GMAIL_SENDER_EMAIL", ""))
	if clientID == "" || clientSecret == "" || refreshToken == "" || sender == "" {
		return errors.New("Gmail API mail is not configured")
	}
	address, err := mail.ParseAddress(sender)
	if err != nil || address.Address != sender || strings.ContainsAny(sender, "\r\n") {
		return errors.New("invalid sender")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	httpClient := &http.Client{Timeout: 12 * time.Second}
	form := url.Values{"client_id": {clientID}, "client_secret": {clientSecret}, "refresh_token": {refreshToken}, "grant_type": {"refresh_token"}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth2.googleapis.com/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := httpClient.Do(req)
	if err != nil {
		return errors.New("Gmail token request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("Gmail token request rejected")
	}
	var credentials struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&credentials); err != nil || credentials.AccessToken == "" {
		return errors.New("Gmail token response invalid")
	}
	path, subject := "/verify-email", "Verify your Pocket Buddy email"
	if purpose == "reset" {
		path, subject = "/reset-password", "Reset your Pocket Buddy password"
	}
	link := origin + path + "#token=" + url.QueryEscape(token)
	message := "From: Pocket Buddy <" + sender + ">\r\nTo: " + email + "\r\nSubject: " + subject + "\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\nOpen this link: " + link + "\r\nThis link expires in one hour.\r\n"
	body, _ := json.Marshal(map[string]string{"raw": base64.RawURLEncoding.EncodeToString([]byte(message))})
	req, err = http.NewRequestWithContext(ctx, http.MethodPost, "https://gmail.googleapis.com/gmail/v1/users/me/messages/send", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+credentials.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		return errors.New("Gmail send request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return errors.New("Gmail rejected message")
	}
	return nil
}

func validateAuthMail(email, purpose, token, origin string) error {
	address, err := mail.ParseAddress(email)
	if err != nil || address.Address != email || strings.ContainsAny(email, "\r\n") || strings.ContainsAny(token, "\r\n") {
		return errors.New("invalid email message")
	}
	if purpose != "verify" && purpose != "reset" {
		return errors.New("invalid email purpose")
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1") {
		return errors.New("invalid web origin")
	}
	return nil
}

const authEmailCooldown = time.Minute

var authMailSender = sendAuthMail

// Serialize token issuance and consumption per user across API instances.
func lockAuthTokens(tx *gorm.DB, userID string) error {
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 519))", userID).Error
}
func issueAuthToken(db *gorm.DB, userID, email, purpose, origin string) error {
	raw, err := randomSecret()
	if err != nil {
		return err
	}
	issued := false
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := lockAuthTokens(tx, userID); err != nil {
			return err
		}
		var user struct {
			ID              string
			EmailVerifiedAt *time.Time
		}
		if err := tx.Raw("SELECT id, email_verified_at FROM users WHERE id = ? AND deleted_at IS NULL FOR UPDATE", userID).Scan(&user).Error; err != nil {
			return err
		}
		if user.ID == "" || (purpose == "verify" && user.EmailVerifiedAt != nil) || (purpose == "reset" && user.EmailVerifiedAt == nil) {
			return nil
		}
		var recent int64
		if err := tx.Table("auth_tokens").Where("user_id = ? AND purpose = ? AND created_at > ?", userID, purpose, time.Now().UTC().Add(-authEmailCooldown)).Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			return nil
		}
		if err := tx.Exec("DELETE FROM auth_tokens WHERE user_id = ? AND purpose = ?", userID, purpose).Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO auth_tokens (id,user_id,token_hash,purpose,expires_at) VALUES (?,?,?,?,?)", uuid.NewString(), userID, secretHash(raw), purpose, time.Now().UTC().Add(time.Hour)).Error; err != nil {
			return err
		}
		issued = true
		return nil
	})
	if err != nil {
		return err
	}
	if issued {
		sender := authMailSender
		provider := safeMailProviderName(env("MAIL_PROVIDER", "mailpit"))
		go func() {
			// Keep the token valid after an ambiguous provider failure: the provider
			// may have accepted the message before the connection timed out. The
			// account cooldown allows a safe resend and expiry still bounds its life.
			if sender(email, purpose, raw, origin) != nil {
				// Log only a fixed provider label; errors can contain recipient data.
				slog.Error("transactional email delivery failed", "provider", provider)
			}
		}()
	}
	return nil
}

func safeMailProviderName(provider string) string {
	switch provider {
	case "mailpit", "gmail_api", "brevo":
		return provider
	default:
		return "unknown"
	}
}

func requestAuthToken(db *gorm.DB, purpose, origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Email string `json:"email"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "Enter an email address"})
			return
		}
		email := strings.ToLower(strings.TrimSpace(input.Email))
		if purpose == "reset" && strings.EqualFold(email, strings.TrimSpace(os.Getenv("DEMO_ACCOUNT_EMAIL"))) {
			c.Status(http.StatusAccepted)
			return
		}
		var user authUser
		query := db.Table("users").Where("email = ? AND deleted_at IS NULL", email)
		if purpose == "verify" {
			query = query.Where("email_verified_at IS NULL")
		} else {
			query = query.Where("email_verified_at IS NOT NULL")
		}
		if query.Take(&user).Error == nil {
			_ = issueAuthToken(db, user.ID, user.Email, purpose, origin)
		}
		c.Status(http.StatusAccepted)
	}
}

// The shared demo is public and its credentials are disclosed by the UI.
// Keep its seeded financial records and credentials immutable to visitors.
func protectDemoWrites() gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := c.Get("auth")
		if ok && strings.EqualFold(identity.(authContext).Email, strings.TrimSpace(os.Getenv("DEMO_ACCOUNT_EMAIL"))) && c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead && c.Request.URL.Path != "/api/auth/logout" && c.Request.URL.Path != "/api/auth/me" && c.Request.URL.Path != "/api/transactions/extract" {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "The shared demo account is read-only"})
			return
		}
		c.Next()
	}
}

var errInvalidAuthToken = errors.New("invalid auth token")

// Check the link without consuming it; tokens are sent in the request body, not URLs.
func checkAuthToken(db *gorm.DB, purpose string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Token string `json:"token"`
		}
		if c.ShouldBindJSON(&input) != nil || input.Token == "" {
			c.JSON(400, gin.H{"error": "Link is invalid or expired", "code": "invalid_link"})
			return
		}
		query := db.Table("auth_tokens AS t").Joins("JOIN users AS u ON u.id = t.user_id").Where("t.token_hash = ? AND t.purpose = ? AND t.expires_at > ? AND u.deleted_at IS NULL", secretHash(input.Token), purpose, time.Now().UTC())
		if purpose == "verify" {
			query = query.Where("u.email_verified_at IS NULL")
		} else {
			query = query.Where("u.email_verified_at IS NOT NULL")
		}
		var count int64
		if err := query.Count(&count).Error; err != nil {
			c.JSON(500, gin.H{"error": "Could not check the link. Try again."})
			return
		}
		if count == 0 {
			c.JSON(400, gin.H{"error": "Link is invalid or expired", "code": "invalid_link"})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func confirmAuthToken(db *gorm.DB, purpose string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Token    string `json:"token"`
			Password string `json:"password"`
		}
		if c.ShouldBindJSON(&input) != nil || input.Token == "" || len(input.Password) < 12 || len(input.Password) > 128 {
			c.JSON(400, gin.H{"error": "Enter a valid token and password"})
			return
		}
		passwordHash, err := hashPassword(input.Password)
		if err != nil {
			c.JSON(500, gin.H{"error": "Could not save password"})
			return
		}
		err = db.Transaction(func(tx *gorm.DB) error {
			hash := secretHash(input.Token)
			var candidate struct{ UserID string }
			if err := tx.Raw("SELECT user_id FROM auth_tokens WHERE token_hash = ? AND purpose = ? AND expires_at > ?", hash, purpose, time.Now().UTC()).Scan(&candidate).Error; err != nil {
				return err
			}
			if candidate.UserID == "" {
				return errInvalidAuthToken
			}
			if err := lockAuthTokens(tx, candidate.UserID); err != nil {
				return err
			}
			var user struct {
				ID              string
				EmailVerifiedAt *time.Time
			}
			if err := tx.Raw("SELECT id, email_verified_at FROM users WHERE id = ? AND deleted_at IS NULL FOR UPDATE", candidate.UserID).Scan(&user).Error; err != nil {
				return err
			}
			if user.ID == "" || (purpose == "verify" && user.EmailVerifiedAt != nil) || (purpose == "reset" && user.EmailVerifiedAt == nil) {
				return errInvalidAuthToken
			}
			var token struct{ ID string }
			if err := tx.Raw("SELECT id FROM auth_tokens WHERE user_id = ? AND token_hash = ? AND purpose = ? AND expires_at > ? FOR UPDATE", candidate.UserID, hash, purpose, time.Now().UTC()).Scan(&token).Error; err != nil {
				return err
			}
			if token.ID == "" {
				return errInvalidAuthToken
			}
			now := time.Now().UTC()
			if purpose == "verify" {
				if err := tx.Exec("UPDATE users SET password_hash = ?, email_verified_at = ?, updated_at = ? WHERE id = ?", passwordHash, now, now, user.ID).Error; err != nil {
					return err
				}
			} else {
				if err := tx.Exec("UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?", passwordHash, now, user.ID).Error; err != nil {
					return err
				}
			}
			if err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", user.ID).Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM auth_tokens WHERE user_id = ?", user.ID).Error
		})
		if errors.Is(err, errInvalidAuthToken) {
			c.JSON(400, gin.H{"error": "Link is invalid or expired", "code": "invalid_link"})
			return
		}
		if err != nil {
			c.JSON(500, gin.H{"error": "Could not save password. Try again."})
			return
		}
		c.Status(http.StatusNoContent)
	}
}

func deleteAccount(db *gorm.DB, secure bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := c.MustGet("auth").(authContext)
		if strings.EqualFold(identity.Email, strings.TrimSpace(os.Getenv("DEMO_ACCOUNT_EMAIL"))) {
			c.JSON(http.StatusForbidden, gin.H{"error": "The shared demo account cannot be deleted"})
			return
		}
		var input struct {
			Password string `json:"password"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Enter your password"})
			return
		}
		var user authUser
		if db.Table("users").Where("id = ? AND deleted_at IS NULL", identity.UserID).Take(&user).Error != nil || !verifyPassword(input.Password, user.PasswordHash) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "Password is incorrect"})
			return
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := lockCategoryChanges(tx, identity.UserID); err != nil {
				return err
			}
			now := time.Now().UTC()
			if err := tx.Exec("UPDATE users SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL", now, now, identity.UserID).Error; err != nil {
				return err
			}
			// Preserve any earlier transaction deletion and its original purge date.
			if err := tx.Exec("UPDATE transactions SET deleted_at = ?, purge_at = ? WHERE user_id = ? AND deleted_at IS NULL", now, now.Add(30*24*time.Hour), identity.UserID).Error; err != nil {
				return err
			}
			for _, table := range []string{"categories", "budgets", "recurring_transactions", "recurring_occurrences"} {
				if err := tx.Exec("UPDATE "+table+" SET deleted_at = ? WHERE user_id = ? AND deleted_at IS NULL", now, identity.UserID).Error; err != nil {
					return err
				}
			}
			if err := tx.Exec("DELETE FROM sessions WHERE user_id = ?", identity.UserID).Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM auth_tokens WHERE user_id = ?", identity.UserID).Error
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not delete account"})
			return
		}
		clearAuthCookies(c, secure)
		c.Status(http.StatusNoContent)
	}
}

// Purges only explicitly deleted accounts, after their 30-day retention period.
// Foreign keys remove their associated records atomically.
const accountPurgeBatchSize = 25

func purgeDeletedAccounts(db *gorm.DB) error {
	return db.Exec(`DELETE FROM users WHERE id IN (
		SELECT id FROM users WHERE deleted_at IS NOT NULL AND deleted_at <= ?
		ORDER BY deleted_at, id FOR UPDATE SKIP LOCKED LIMIT ?
	)`, time.Now().UTC().Add(-30*24*time.Hour), accountPurgeBatchSize).Error
}

func startAccountPurge(db *gorm.DB) {
	go func() {
		for {
			if err := purgeDeletedAccounts(db); err != nil {
				slog.Error("background operation failed", "operation", "account_retention_cleanup")
			}
			time.Sleep(time.Hour)
		}
	}()
}
