package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	demoInactivity            = 30 * time.Minute
	demoLifetime              = 24 * time.Hour
	demoActivityWriteInterval = time.Minute
	demoCleanupInterval       = time.Hour
	demoCleanupBatchSize      = 25
)

type demoLimits struct {
	Active        int
	Daily         int
	Retained      int
	Transactions  int
	Categories    int
	Budgets       int
	Recurring     int
	Occurrences   int
	ResetsPerHour int
	PerIPPerHour  int
}

func positiveEnv(name string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("%s must be a positive integer", name)
	}
	return n, nil
}

func readDemoLimits() (demoLimits, error) {
	var d demoLimits
	var err error
	values := []struct {
		name     string
		fallback int
		target   *int
	}{
		{"DEMO_MAX_ACTIVE", 25, &d.Active}, {"DEMO_MAX_DAILY", 100, &d.Daily}, {"DEMO_MAX_RETAINED", 150, &d.Retained},
		{"DEMO_MAX_TRANSACTIONS", 100, &d.Transactions}, {"DEMO_MAX_CATEGORIES", 30, &d.Categories}, {"DEMO_MAX_BUDGETS", 20, &d.Budgets},
		{"DEMO_MAX_RECURRING", 20, &d.Recurring}, {"DEMO_MAX_OCCURRENCES", 100, &d.Occurrences}, {"DEMO_MAX_RESETS_PER_HOUR", 3, &d.ResetsPerHour}, {"DEMO_MAX_PER_IP_PER_HOUR", 5, &d.PerIPPerHour},
	}
	for _, item := range values {
		if *item.target, err = positiveEnv(item.name, item.fallback); err != nil {
			return d, err
		}
	}
	return d, nil
}

func demoEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("DEMO_ENABLED")), "true")
}

func demoLifecycle(db *gorm.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity, ok := c.Get("auth")
		if ok {
			a := identity.(authContext)
			if a.AccountType == "demo" {
				if !demoEnabled() || c.Request.URL.Path == "/api/transactions/extract" || c.Request.URL.Path == "/api/auth/account" {
					if c.Request.URL.Path == "/api/transactions/extract" {
						slogDemo("demo.authorization", "receipt_scan_denied", c.GetString("request_id"), a.UserID)
						c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "Receipt scanning is unavailable in demo mode", "code": "demo_feature_disabled"})
						return
					}
					if c.Request.URL.Path == "/api/auth/account" {
						slogDemo("demo.authorization", "account_delete_denied", c.GetString("request_id"), a.UserID)
						c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "This operation is unavailable for demo accounts", "code": "demo_forbidden"})
						return
					}
					slogDemo("demo.session", "disabled", c.GetString("request_id"), a.UserID)
					c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
					return
				}
				var valid bool
				now := time.Now().UTC()
				if err := db.Raw("SELECT EXISTS(SELECT 1 FROM users u WHERE u.id=? AND u.account_type='demo' AND u.demo_revoked_at IS NULL AND u.demo_expires_at>? AND u.demo_idle_expires_at>? AND u.deleted_at IS NULL AND EXISTS(SELECT 1 FROM sessions s WHERE s.id=? AND s.user_id=u.id AND s.expires_at>?))", a.UserID, now, now, a.SessionID, now).Scan(&valid).Error; err != nil || !valid {
					slogDemo("demo.session", "expired_or_revoked", c.GetString("request_id"), a.UserID)
					c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
					return
				}
				c.Next()
				if c.Request.Method == http.MethodPost || c.Request.Method == http.MethodPut || c.Request.Method == http.MethodPatch || c.Request.Method == http.MethodDelete {
					route := c.FullPath()
					if route != "/api/auth/logout" && route != "/api/auth/demo/reset" {
						slogDemoWith("demo.resource", strings.ToLower(c.Request.Method), c.GetString("request_id"), a.UserID, "route", route, "status", c.Writer.Status())
					}
				}
				return
			}
		}
		c.Next()
	}
}

func persistDemoActivity(db *gorm.DB, userID, sessionID string, now, idle time.Time) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var lockedID string
		if err := tx.Raw("SELECT id FROM users WHERE id=? AND account_type='demo' AND demo_revoked_at IS NULL AND demo_expires_at>? AND demo_idle_expires_at>? AND deleted_at IS NULL FOR UPDATE", userID, now, now).Scan(&lockedID).Error; err != nil {
			return err
		}
		if lockedID == "" {
			return errDemoExpired
		}
		result := tx.Exec("UPDATE sessions SET expires_at=?,last_activity_at=? WHERE id=? AND user_id=? AND last_activity_at<=?", idle, now, sessionID, userID, now.Add(-demoActivityWriteInterval))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			var valid bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM sessions WHERE id=? AND user_id=? AND expires_at>?)", sessionID, userID, now).Scan(&valid).Error; err != nil {
				return err
			}
			if !valid {
				return errDemoExpired
			}
			return nil
		}
		result = tx.Exec("UPDATE users SET demo_idle_expires_at=?,updated_at=? WHERE id=? AND account_type='demo' AND demo_revoked_at IS NULL AND demo_expires_at>? AND demo_idle_expires_at>?", idle, now, userID, now, now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errDemoExpired
		}
		return nil
	})
}

func configureDemoLimits(db *gorm.DB, limits demoLimits) error {
	return db.Exec(`UPDATE demo_limits SET active_accounts=?, daily_provisions=?, retained_accounts=?, transaction_writes=?, category_creations=?, budget_creations=?, recurring_creations=?, occurrence_creations=?, reset_per_hour=? WHERE singleton`, limits.Active, limits.Daily, limits.Retained, limits.Transactions, limits.Categories, limits.Budgets, limits.Recurring, limits.Occurrences, limits.ResetsPerHour).Error
}

var demoIPWindows = struct {
	sync.Mutex
	items   map[string]attemptWindow
	cleaned time.Time
}{items: make(map[string]attemptWindow)}

func demoCreationRateLimit(limit int) gin.HandlerFunc {
	return func(c *gin.Context) {
		now := time.Now().UTC()
		key := c.ClientIP()
		demoIPWindows.Lock()
		if now.Sub(demoIPWindows.cleaned) >= time.Hour {
			for k, v := range demoIPWindows.items {
				if now.Sub(v.start) >= time.Hour {
					delete(demoIPWindows.items, k)
				}
			}
			demoIPWindows.cleaned = now
		}
		if len(demoIPWindows.items) > 10_000 {
			for k := range demoIPWindows.items {
				delete(demoIPWindows.items, k)
				if len(demoIPWindows.items) <= 8_000 {
					break
				}
			}
		}
		w := demoIPWindows.items[key]
		if now.Sub(w.start) >= time.Hour {
			w = attemptWindow{start: now}
		}
		w.count++
		demoIPWindows.items[key] = w
		demoIPWindows.Unlock()
		if w.count > limit {
			slogDemo("demo.provision", "rate_limited", c.GetString("request_id"), "")
			c.Header("Retry-After", "3600")
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{"error": "Demo account creation limit reached", "code": "demo_rate_limited"})
			return
		}
		c.Next()
	}
}

var (
	errDemoDisabled   = errors.New("demo_disabled")
	errDemoCapacity   = errors.New("demo_capacity")
	errDemoDaily      = errors.New("demo_daily_limit")
	errDemoExpired    = errors.New("demo_expired")
	errDemoResetLimit = errors.New("demo_reset_limit")
)

func writeDemoError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, errDemoDisabled):
		c.AbortWithStatusJSON(503, gin.H{"error": "Demo access is temporarily unavailable", "code": "demo_disabled"})
	case errors.Is(err, errDemoCapacity):
		c.AbortWithStatusJSON(503, gin.H{"error": "Demo capacity is currently full", "code": "demo_capacity"})
	case errors.Is(err, errDemoDaily):
		c.Header("Retry-After", "3600")
		c.AbortWithStatusJSON(429, gin.H{"error": "Daily demo account limit reached", "code": "demo_rate_limited"})
	case errors.Is(err, errDemoExpired):
		c.AbortWithStatusJSON(401, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
	case errors.Is(err, errDemoResetLimit):
		c.Header("Retry-After", "3600")
		c.AbortWithStatusJSON(429, gin.H{"error": "Demo reset limit reached", "code": "demo_limit_reached"})
	default:
		return false
	}
	return true
}

func writeDemoWriteError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	identity, ok := c.Get("auth")
	if !ok || identity.(authContext).AccountType != "demo" {
		return false
	}
	message := strings.ToLower(err.Error())
	if strings.Contains(message, "demo_expired") {
		c.AbortWithStatusJSON(401, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
		return true
	}
	if strings.Contains(message, "demo_limit_") {
		c.AbortWithStatusJSON(429, gin.H{"error": "This demo account has reached a resource limit", "code": "demo_limit_reached"})
		return true
	}
	return false
}

func provisionDemo(db *gorm.DB, c *gin.Context, secure bool, limits demoLimits) error {
	if !demoEnabled() {
		return errDemoDisabled
	}
	now := time.Now().UTC()
	userID := uuid.NewString()
	email := "demo-" + userID + "@demo.invalid"
	var rawSession, rawCSRF string
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 991))", "pocket-buddy-demo-admission").Error; err != nil {
			return err
		}
		var retained, active int64
		if err := tx.Table("users").Where("account_type='demo'").Count(&retained).Error; err != nil {
			return err
		}
		if retained >= int64(limits.Retained) {
			return errDemoCapacity
		}
		if err := tx.Table("users").Where("account_type='demo' AND demo_revoked_at IS NULL AND demo_expires_at>? AND demo_idle_expires_at>? AND deleted_at IS NULL", now, now).Count(&active).Error; err != nil {
			return err
		}
		if active >= int64(limits.Active) {
			return errDemoCapacity
		}
		day := now.Format("2006-01-02")
		if err := tx.Exec("INSERT INTO demo_daily_provisions(utc_day,provisioned_count) VALUES (?,0) ON CONFLICT DO NOTHING", day).Error; err != nil {
			return err
		}
		var today int
		if err := tx.Raw("SELECT provisioned_count FROM demo_daily_provisions WHERE utc_day=? FOR UPDATE", day).Scan(&today).Error; err != nil {
			return err
		}
		if today >= limits.Daily {
			return errDemoDaily
		}
		if err := tx.Exec("UPDATE demo_daily_provisions SET provisioned_count=provisioned_count+1 WHERE utc_day=?", day).Error; err != nil {
			return err
		}
		user := authUser{ID: userID, Email: email, Name: "Demo Account", EmailVerifiedAt: &now, PasswordHash: pendingPasswordHash, Currency: "IDR", Locale: "en", Opening: 5_000_000, TransactionEntryDefault: "manual", AccountType: "demo", DemoExpiresAt: &[]time.Time{now.Add(demoLifetime)}[0], DemoIdleExpiresAt: &[]time.Time{now.Add(demoInactivity)}[0]}
		if err := tx.Table("users").Create(&user).Error; err != nil {
			return err
		}
		if err := tx.Exec("SELECT set_config('pocket_buddy.demo_seed','on',true)").Error; err != nil {
			return err
		}
		if err := insertDemoData(tx, userID, now); err != nil {
			return err
		}
		if err := tx.Exec("SELECT set_config('pocket_buddy.demo_seed','off',true)").Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO demo_usage(user_id) VALUES (?)", userID).Error; err != nil {
			return err
		}
		var sessionErr error
		rawSession, rawCSRF, sessionErr = newSession(tx, userID, minTime(now.Add(demoInactivity), now.Add(demoLifetime)))
		return sessionErr
	})
	if err != nil {
		return err
	}
	setAuthCookies(c, rawSession, rawCSRF, secure, demoInactivity)
	slogDemo("demo.provision", "success", c.GetString("request_id"), userID)
	c.JSON(http.StatusCreated, gin.H{"user": gin.H{"id": userID, "email": email, "name": "Demo Account", "accountType": "demo", "expiresAt": now.Add(demoLifetime)}, "csrfToken": rawCSRF})
	return nil
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func demoStart(db *gorm.DB, secure bool, limits demoLimits) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !demoEnabled() {
			writeDemoError(c, errDemoDisabled)
			return
		}
		if err := provisionDemo(db, c, secure, limits); err != nil {
			if writeDemoError(c, err) {
				return
			}
			slogDemoError(c, "provision_failed")
			c.JSON(500, gin.H{"error": "Could not start demo", "code": "demo_unavailable"})
		}
	}
}

func slogDemoError(c *gin.Context, event string) {
	slogDemo("demo.provision", event, c.GetString("request_id"), "")
}

func slogDemo(event, reason, requestID, accountID string) {
	attrs := []any{"event", event, "reason", reason}
	if requestID != "" {
		attrs = append(attrs, "request_id", requestID)
	}
	if accountID != "" {
		attrs = append(attrs, "demo_account_id", accountID)
	}
	slog.Info("demo event", attrs...)
}

func slogDemoWith(event, reason, requestID, accountID string, extra ...any) {
	attrs := []any{"event", event, "reason", reason}
	if requestID != "" {
		attrs = append(attrs, "request_id", requestID)
	}
	if accountID != "" {
		attrs = append(attrs, "demo_account_id", accountID)
	}
	attrs = append(attrs, extra...)
	slog.Info("demo event", attrs...)
}

// retireLegacyDemoAccount targets only the owner-verified UUID and preserves
// its records. It never discovers or matches an account by email.
func retireLegacyDemoAccount(db *gorm.DB, userID string) error {
	if _, err := uuid.Parse(userID); err != nil {
		return errors.New("legacy shared demo UUID is invalid")
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		var alreadyRetired bool
		if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM retired_shared_demo_accounts WHERE user_id=?)", userID).Scan(&alreadyRetired).Error; err != nil {
			return err
		}
		var accountType string
		accountErr := tx.Table("users").Select("account_type").Where("id=?", userID).Take(&accountType).Error
		if errors.Is(accountErr, gorm.ErrRecordNotFound) && alreadyRetired {
			return nil
		}
		if accountErr != nil {
			return errors.New("verified legacy shared demo account was not found")
		}
		if accountType == "registered" {
			now := time.Now().UTC()
			if err := tx.Exec("UPDATE users SET account_type='retired_demo',demo_expires_at=NULL,demo_idle_expires_at=NULL,demo_revoked_at=COALESCE(demo_revoked_at,?),password_hash=?,email_verified_at=NULL,deleted_at=COALESCE(deleted_at,?),updated_at=? WHERE id=? AND account_type='registered'", now, pendingPasswordHash, now, now, userID).Error; err != nil {
				return err
			}
		} else if accountType != "retired_demo" {
			return errors.New("configured legacy account is not a registered or already-retired account")
		}
		if err := tx.Exec("INSERT INTO retired_shared_demo_accounts(user_id) VALUES (?) ON CONFLICT (user_id) DO NOTHING", userID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM sessions WHERE user_id=?", userID).Error; err != nil {
			return err
		}
		if err := tx.Exec("DELETE FROM auth_tokens WHERE user_id=?", userID).Error; err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}
	slogDemo("demo.legacy_retirement", "account_revoked_and_preserved", "", userID)
	return nil
}

func revokeAllDemoSessions(db *gorm.DB) error {
	var revoked int64
	if err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		result := tx.Exec("UPDATE users SET demo_revoked_at=COALESCE(demo_revoked_at,?) WHERE account_type='demo' AND demo_revoked_at IS NULL", now)
		if result.Error != nil {
			return result.Error
		}
		revoked = result.RowsAffected
		return tx.Exec("DELETE FROM sessions WHERE user_id IN (SELECT id FROM users WHERE account_type='demo')").Error
	}); err != nil {
		return err
	}
	if revoked > 0 {
		slogDemoWith("demo.emergency_disable", "revoked", "", "", "accounts", revoked)
	}
	return nil
}

func cleanupExpiredDemos(db *gorm.DB, now time.Time) error {
	result := db.Exec(`DELETE FROM users WHERE id IN (SELECT id FROM users WHERE account_type='demo' AND (demo_expires_at<=? OR demo_idle_expires_at<=? OR demo_revoked_at IS NOT NULL) ORDER BY demo_expires_at,id LIMIT ? FOR UPDATE SKIP LOCKED)`, now, now, demoCleanupBatchSize)
	if result.Error != nil {
		slogDemo("demo.cleanup", "failed", "", "")
		return result.Error
	}
	if result.RowsAffected > 0 {
		slogDemoWith("demo.cleanup", "deleted", "", "", "accounts", result.RowsAffected)
	}
	return db.Exec("DELETE FROM demo_daily_provisions WHERE utc_day < ?", now.UTC().Format("2006-01-02")).Error
}

func startDemoCleanup(db *gorm.DB) {
	go func() {
		ticker := time.NewTicker(demoCleanupInterval)
		defer ticker.Stop()
		for range ticker.C {
			if err := cleanupExpiredDemos(db, time.Now().UTC()); err != nil {
				slogDemo("demo.cleanup", "failed", "", "")
			}
		}
	}()
}

func demoReset(db *gorm.DB, limits demoLimits) gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := c.MustGet("auth").(authContext)
		if identity.AccountType != "demo" {
			c.AbortWithStatusJSON(403, gin.H{"error": "Demo account required", "code": "demo_forbidden"})
			return
		}
		if !demoEnabled() {
			c.AbortWithStatusJSON(401, gin.H{"error": "This demo session has expired", "code": "demo_expired"})
			return
		}
		var expires time.Time
		err := db.Transaction(func(tx *gorm.DB) error {
			var account struct {
				Expires time.Time  `gorm:"column:demo_expires_at"`
				Idle    time.Time  `gorm:"column:demo_idle_expires_at"`
				Revoked *time.Time `gorm:"column:demo_revoked_at"`
			}
			if err := tx.Raw("SELECT demo_expires_at,demo_idle_expires_at,demo_revoked_at FROM users WHERE id=? AND account_type='demo' FOR UPDATE", identity.UserID).Scan(&account).Error; err != nil {
				return err
			}
			now := time.Now().UTC()
			expires = account.Expires
			if account.Expires.IsZero() || account.Expires.Before(now) || account.Idle.Before(now) || account.Revoked != nil {
				return errDemoExpired
			}
			if err := tx.Exec("INSERT INTO demo_usage(user_id) VALUES (?) ON CONFLICT DO NOTHING", identity.UserID).Error; err != nil {
				return err
			}
			var started time.Time
			var count int
			if err := tx.Raw("SELECT reset_window_started_at,reset_count FROM demo_usage WHERE user_id=? FOR UPDATE", identity.UserID).Row().Scan(&started, &count); err != nil {
				return err
			}
			if now.Sub(started) >= time.Hour {
				started = now
				count = 0
			}
			if count >= limits.ResetsPerHour {
				return errDemoResetLimit
			}
			if err := tx.Exec("UPDATE demo_usage SET reset_window_started_at=?,reset_count=? WHERE user_id=?", started, count+1, identity.UserID).Error; err != nil {
				return err
			}
			for _, table := range []string{"recurring_occurrences", "recurring_transactions", "budgets", "transactions", "categories"} {
				if err := tx.Exec("DELETE FROM "+table+" WHERE user_id=?", identity.UserID).Error; err != nil {
					return err
				}
			}
			idle := minTime(now.Add(demoInactivity), expires)
			if err := tx.Exec("UPDATE sessions SET expires_at=?,last_activity_at=? WHERE id=? AND user_id=?", idle, now, identity.SessionID, identity.UserID).Error; err != nil {
				return err
			}
			if err := tx.Exec("UPDATE users SET demo_idle_expires_at=?,updated_at=? WHERE id=?", idle, now, identity.UserID).Error; err != nil {
				return err
			}
			if err := tx.Exec("SELECT set_config('pocket_buddy.demo_seed','on',true)").Error; err != nil {
				return err
			}
			if err := insertDemoData(tx, identity.UserID, now); err != nil {
				return err
			}
			if err := tx.Exec("SELECT set_config('pocket_buddy.demo_seed','off',true)").Error; err != nil {
				return err
			}
			if err := tx.Exec("INSERT INTO demo_usage(user_id) VALUES (?) ON CONFLICT DO NOTHING", identity.UserID).Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM sessions WHERE user_id=? AND id<>?", identity.UserID, identity.SessionID).Error
		})
		if err != nil {
			if writeDemoError(c, err) {
				return
			}
			c.JSON(500, gin.H{"error": "Could not reset demo data", "code": "demo_unavailable"})
			return
		}
		secure := strings.EqualFold(os.Getenv("COOKIE_SECURE"), "true")
		if token, cookieErr := c.Cookie(sessionCookieName); cookieErr == nil {
			c.SetCookie(sessionCookieName, token, int(demoInactivity.Seconds()), "/", "", secure, true)
		}
		if csrf, cookieErr := c.Cookie(csrfCookieName); cookieErr == nil {
			c.SetCookie(csrfCookieName, csrf, int(demoInactivity.Seconds()), "/", "", secure, false)
		}
		slogDemo("demo.reset", "success", c.GetString("request_id"), identity.UserID)
		c.JSON(200, gin.H{"expiresAt": expires, "message": "Demo data reset"})
	}
}
