package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	sessionCookieName = "pocket_buddy_session"
	csrfCookieName    = "pocket_buddy_csrf"
	sessionDuration   = 24 * time.Hour
)

type authSession struct {
	ID             string    `gorm:"type:uuid;primaryKey"`
	UserID         string    `gorm:"type:uuid;not null"`
	TokenHash      string    `gorm:"not null;uniqueIndex"`
	CSRFHash       string    `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	LastActivityAt time.Time `gorm:"not null"`
}

type authUser struct {
	ID                      string     `gorm:"type:uuid;primaryKey"`
	Email                   string     `gorm:"not null"`
	Name                    string     `gorm:"not null;default:''"`
	EmailVerifiedAt         *time.Time `gorm:"column:email_verified_at"`
	PasswordHash            string     `gorm:"column:password_hash;not null"`
	Currency                string     `gorm:"not null"`
	Locale                  string     `gorm:"not null"`
	Opening                 int64      `gorm:"column:opening_balance;not null"`
	TransactionEntryDefault string     `gorm:"column:transaction_entry_default;not null"`
	AccountType             string     `gorm:"column:account_type;not null"`
	DemoExpiresAt           *time.Time `gorm:"column:demo_expires_at"`
	DemoIdleExpiresAt       *time.Time `gorm:"column:demo_idle_expires_at"`
	DemoRevokedAt           *time.Time `gorm:"column:demo_revoked_at"`
}

type authContext struct {
	UserID      string
	Email       string
	Name        string
	CSRF        string
	SessionID   string
	AccountType string
}

func registerAuthRoutes(r *gin.Engine, db *gorm.DB, origin string, secureCookies bool, registrationEnabled bool, configuredLimits ...demoLimits) {
	limits := demoLimits{Active: 25, Daily: 100, Retained: 150, Transactions: 100, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5}
	if len(configuredLimits) > 0 {
		limits = configuredLimits[0]
	}
	r.GET("/api/auth/config", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"publicRegistrationEnabled": registrationEnabled, "demoEnabled": demoEnabled()})
	})
	r.POST("/api/auth/demo", requireOrigin(origin), demoCreationRateLimit(limits.PerIPPerHour), demoStart(db, secureCookies, limits))
	r.POST("/api/auth/register", requireOrigin(origin), authRateLimit(), registerAccountWhenEnabled(db, origin, registrationEnabled))
	r.POST("/api/auth/login", requireOrigin(origin), authRateLimit(), login(db, secureCookies, origin))
	r.POST("/api/auth/verification/request", requireOrigin(origin), authRateLimit(), requestAuthToken(db, "verify", origin))
	r.POST("/api/auth/verification/check", requireOrigin(origin), authLinkRateLimit(), checkAuthToken(db, "verify"))
	r.POST("/api/auth/verification/confirm", requireOrigin(origin), authRateLimit(), confirmAuthToken(db, "verify"))
	r.POST("/api/auth/password-reset/request", requireOrigin(origin), authRateLimit(), requestAuthToken(db, "reset", origin))
	r.POST("/api/auth/password-reset/check", requireOrigin(origin), authLinkRateLimit(), checkAuthToken(db, "reset"))
	r.POST("/api/auth/password-reset/confirm", requireOrigin(origin), authRateLimit(), confirmAuthToken(db, "reset"))

	auth := r.Group("/api")
	auth.Use(loadSession(db))
	auth.Use(demoLifecycle(db))
	auth.GET("/auth/me", func(c *gin.Context) {
		identity := c.MustGet("auth").(authContext)
		user := gin.H{"id": identity.UserID, "email": identity.Email, "name": identity.Name, "accountType": identity.AccountType}
		if identity.AccountType == "demo" {
			var expires time.Time
			_ = db.Table("users").Select("demo_expires_at").Where("id=?", identity.UserID).Scan(&expires).Error
			user["expiresAt"] = expires
		}
		c.JSON(http.StatusOK, gin.H{"user": user, "csrfToken": identity.CSRF})
	})
	auth.POST("/auth/logout", requireOrigin(origin), requireCSRF(), logout(db, secureCookies))
	auth.DELETE("/auth/account", requireOrigin(origin), requireCSRF(), deleteAccount(db, secureCookies))
	auth.POST("/auth/demo/reset", requireOrigin(origin), requireCSRF(), demoReset(db, limits))

	registerTransactionRoutes(auth, db, origin)
	registerExtractionRoutes(auth, db, origin)
	registerCategoryRoutes(auth, db, origin)
	registerBudgetRoutes(auth, db, origin)
	registerRecurringRoutes(auth, db, origin)
}

func registerAccountWhenEnabled(db *gorm.DB, origin string, enabled bool) gin.HandlerFunc {
	if !enabled {
		return func(c *gin.Context) {
			c.JSON(http.StatusForbidden, gin.H{"error": "New account registration is temporarily unavailable"})
		}
	}
	return registerAccount(db, origin)
}

// Pending accounts cannot authenticate; their password is chosen only after email verification.
const pendingPasswordHash = "!"

func registerAccount(db *gorm.DB, origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Email string `json:"email" binding:"required"`
			Name  string `json:"name"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "Enter a valid email address"})
			return
		}
		input.Email = strings.ToLower(strings.TrimSpace(input.Email))
		input.Name = strings.TrimSpace(input.Name)
		if len([]rune(input.Name)) == 0 || len([]rune(input.Name)) > 80 || strings.ContainsAny(input.Name, "\r\n") {
			c.JSON(400, gin.H{"error": "Enter a name of 1 to 80 characters"})
			return
		}
		address, err := mail.ParseAddress(input.Email)
		if len(input.Email) > 254 || err != nil || address.Address != input.Email || strings.ContainsAny(input.Email, "\r\n") {
			c.JSON(400, gin.H{"error": "Enter a valid email address"})
			return
		}
		user := authUser{ID: uuid.NewString(), Email: input.Email, Name: input.Name, PasswordHash: pendingPasswordHash, Currency: "IDR", Locale: "en", Opening: 0, TransactionEntryDefault: "manual", AccountType: "registered"}
		result := db.Table("users").Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "email"}}, DoNothing: true}).Create(&user)
		if result.Error != nil {
			c.JSON(500, gin.H{"error": "Could not create account"})
			return
		}
		// Existing verified or deleted accounts are left untouched. Repeated pending
		// registrations request a link without ever adopting a supplied password.
		var pending authUser
		if db.Table("users").Where("email = ? AND deleted_at IS NULL AND email_verified_at IS NULL", input.Email).Take(&pending).Error == nil {
			_ = issueAuthToken(db, pending.ID, pending.Email, "verify", origin)
		}
		c.JSON(http.StatusCreated, gin.H{"message": "If eligible, a verification link will be sent"})
	}
}

// A fixed, non-secret dummy hash keeps unknown and pending logins on the same
// expensive password-verification path as ordinary invalid logins.
const dummyPasswordHash = "$argon2id$v=19$m=65536,t=3,p=2$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func login(db *gorm.DB, secure bool, origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input struct {
			Email    string `json:"email" binding:"required"`
			Password string `json:"password" binding:"required"`
		}
		if c.ShouldBindJSON(&input) != nil {
			c.JSON(400, gin.H{"error": "Enter your email and password"})
			return
		}
		var user authUser
		err := db.Table("users").Where("email = ? AND account_type = 'registered' AND deleted_at IS NULL", strings.ToLower(strings.TrimSpace(input.Email))).Take(&user).Error
		encoded := dummyPasswordHash
		if err == nil && user.EmailVerifiedAt != nil {
			encoded = user.PasswordHash
		}
		valid := verifyPassword(input.Password, encoded)
		if err == nil && user.EmailVerifiedAt == nil {
			_ = issueAuthToken(db, user.ID, user.Email, "verify", origin)
		}
		if err != nil || user.EmailVerifiedAt == nil || !valid {
			c.JSON(401, gin.H{"error": "Check your email and password. If your account needs verification, check your inbox."})
			return
		}
		csrf, err := createSession(db, user.ID, c, secure)
		if err != nil {
			c.JSON(500, gin.H{"error": "Could not start session"})
			return
		}
		c.JSON(200, gin.H{"user": gin.H{"id": user.ID, "email": user.Email, "name": user.Name}, "csrfToken": csrf})
	}
}

func loadSession(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		rawToken, err := c.Cookie(sessionCookieName)
		if err != nil || rawToken == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Sign in required"})
			return
		}
		var result struct {
			SessionID         string
			UserID            string
			Email             string
			Name              string
			TokenHash         string
			CSRFHash          string
			ExpiresAt         time.Time
			LastActivityAt    time.Time
			AccountType       string
			DemoExpiresAt     *time.Time
			DemoIdleExpiresAt *time.Time
			DemoRevokedAt     *time.Time
		}
		err = db.Table("sessions").Select("sessions.id AS session_id, sessions.user_id, users.email, users.name, sessions.token_hash, sessions.csrf_hash, sessions.expires_at, sessions.last_activity_at, users.account_type, users.demo_expires_at, users.demo_idle_expires_at, users.demo_revoked_at").Joins("JOIN users ON users.id = sessions.user_id").Where("sessions.token_hash = ? AND users.deleted_at IS NULL AND users.email_verified_at IS NOT NULL", secretHash(rawToken)).Take(&result).Error
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Sign in required"})
			return
		}
		if result.AccountType != "registered" && result.AccountType != "demo" {
			clearAuthCookies(c, strings.EqualFold(os.Getenv("COOKIE_SECURE"), "true"))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Sign in required"})
			return
		}
		now := time.Now().UTC()
		if result.AccountType == "demo" && (result.DemoRevokedAt != nil || result.DemoExpiresAt == nil || !result.DemoExpiresAt.After(now) || result.DemoIdleExpiresAt == nil || !result.DemoIdleExpiresAt.After(now) || !result.ExpiresAt.After(now) || !demoEnabled()) {
			clearAuthCookies(c, strings.EqualFold(os.Getenv("COOKIE_SECURE"), "true"))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
			return
		}
		if result.AccountType != "demo" && !result.ExpiresAt.After(now) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "Sign in required"})
			return
		}
		csrf, _ := c.Cookie(csrfCookieName)
		c.Set("auth", authContext{UserID: result.UserID, Email: result.Email, Name: result.Name, CSRF: csrf, SessionID: result.SessionID, AccountType: result.AccountType})
		c.Set("csrf_hash", result.CSRFHash)
		if result.AccountType == "demo" && qualifyingDemoActivity(c) && now.Sub(result.LastActivityAt) >= demoActivityWriteInterval {
			idle := minTime(now.Add(demoInactivity), *result.DemoExpiresAt)
			if err := persistDemoActivity(db, result.UserID, result.SessionID, now, idle); err != nil {
				if errors.Is(err, errDemoExpired) {
					clearAuthCookies(c, strings.EqualFold(os.Getenv("COOKIE_SECURE"), "true"))
					c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
				} else {
					c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Demo session could not be refreshed", "code": "demo_unavailable"})
				}
				return
			}
			c.SetSameSite(http.SameSiteStrictMode)
			secure := strings.EqualFold(os.Getenv("COOKIE_SECURE"), "true")
			c.SetCookie(sessionCookieName, rawToken, int(demoInactivity.Seconds()), "/", "", secure, true)
			if rawCSRF, cookieErr := c.Cookie(csrfCookieName); cookieErr == nil {
				c.SetCookie(csrfCookieName, rawCSRF, int(demoInactivity.Seconds()), "/", "", secure, false)
			}
		}
		c.Next()
	}
}

func qualifyingDemoActivity(c *gin.Context) bool {
	if c.Request.URL.Path == "/api/auth/me" || c.Request.URL.Path == "/api/recurring/sync" || c.Request.URL.Path == "/api/auth/logout" {
		return false
	}
	return true
}

func logout(db *gorm.DB, secure bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		if token, err := c.Cookie(sessionCookieName); err == nil {
			db.Table("sessions").Where("token_hash = ?", secretHash(token)).Delete(&authSession{})
		}
		clearAuthCookies(c, secure)
		c.Status(http.StatusNoContent)
	}
}

func requireOrigin(origin string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.GetHeader("Origin") != origin {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Request origin is not allowed"})
			return
		}
		c.Next()
	}
}

func requireCSRF() gin.HandlerFunc {
	return func(c *gin.Context) {
		cookie, cookieErr := c.Cookie(csrfCookieName)
		header := c.GetHeader("X-CSRF-Token")
		stored, _ := c.Get("csrf_hash")
		if cookieErr != nil || header == "" || subtle.ConstantTimeCompare([]byte(cookie), []byte(header)) != 1 || secretHash(cookie) != stored.(string) {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "CSRF validation failed"})
			return
		}
		c.Next()
	}
}

func createSession(db *gorm.DB, userID string, c *gin.Context, secure bool) (string, error) {
	if oldToken, err := c.Cookie(sessionCookieName); err == nil && oldToken != "" {
		if err := db.Table("sessions").Where("token_hash = ?", secretHash(oldToken)).Delete(&authSession{}).Error; err != nil {
			return "", err
		}
	}
	token, csrf, err := newSession(db, userID, time.Now().UTC().Add(sessionDuration))
	if err != nil {
		return "", err
	}
	setAuthCookies(c, token, csrf, secure, sessionDuration)
	return csrf, nil
}

func newSession(db *gorm.DB, userID string, expires time.Time) (string, string, error) {
	token, err := randomSecret()
	if err != nil {
		return "", "", err
	}
	csrf, err := randomSecret()
	if err != nil {
		return "", "", err
	}
	now := time.Now().UTC()
	session := authSession{ID: uuid.NewString(), UserID: userID, TokenHash: secretHash(token), CSRFHash: secretHash(csrf), ExpiresAt: expires, LastActivityAt: now}
	if err := db.Table("sessions").Create(&session).Error; err != nil {
		return "", "", err
	}
	return token, csrf, nil
}

func setAuthCookies(c *gin.Context, token, csrf string, secure bool, duration time.Duration) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(sessionCookieName, token, int(duration.Seconds()), "/", "", secure, true)
	c.SetCookie(csrfCookieName, csrf, int(duration.Seconds()), "/", "", secure, false)
}

func clearAuthCookies(c *gin.Context, secure bool) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(sessionCookieName, "", -1, "/", "", secure, true)
	c.SetCookie(csrfCookieName, "", -1, "/", "", secure, false)
}

func randomSecret() (string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(secret), nil
}

func secretHash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	const memory, iterations, parallelism = uint32(64 * 1024), uint32(3), uint8(2)
	hash := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, 32)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", memory, iterations, parallelism, base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(hash)), nil
}

func verifyPassword(password, encoded string) bool {
	var memory, iterations uint32
	var parallelism uint8
	var saltText string
	if _, err := fmt.Sscanf(encoded, "$argon2id$v=19$m=%d,t=%d,p=%d$%s", &memory, &iterations, &parallelism, &saltText); err != nil {
		return false
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || memory < 8*1024 || memory > 256*1024 || iterations == 0 || iterations > 10 || parallelism == 0 || parallelism > 8 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 16 || len(salt) > 64 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) < 16 || len(expected) > 64 {
		return false
	}
	actual := argon2.IDKey([]byte(password), salt, iterations, memory, parallelism, uint32(len(expected)))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

type attemptWindow struct {
	count int
	start time.Time
}

var authAttempts = struct {
	sync.Mutex
	byIP        map[string]attemptWindow
	lastCleanup time.Time
}{byIP: make(map[string]attemptWindow)}

func authRateLimit() gin.HandlerFunc     { return authRateLimitFor("auth", 10) }
func authLinkRateLimit() gin.HandlerFunc { return authRateLimitFor("link-check", 30) }
func authRateLimitFor(scope string, limit int) gin.HandlerFunc {
	return func(c *gin.Context) {
		now := time.Now()
		ip := scope + ":" + c.ClientIP()
		authAttempts.Lock()
		if now.Sub(authAttempts.lastCleanup) > 15*time.Minute {
			for key, old := range authAttempts.byIP {
				if now.Sub(old.start) >= 15*time.Minute {
					delete(authAttempts.byIP, key)
				}
			}
			authAttempts.lastCleanup = now
		}
		window := authAttempts.byIP[ip]
		if now.Sub(window.start) >= 15*time.Minute {
			window = attemptWindow{start: now}
		}
		window.count++
		authAttempts.byIP[ip] = window
		authAttempts.Unlock()
		if window.count > limit {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "Try again later"})
			return
		}
		c.Next()
	}
}
