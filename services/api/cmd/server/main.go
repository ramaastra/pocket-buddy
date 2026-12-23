package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/golang-migrate/migrate/v4"
	postgresmigrate "github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	migrationfiles "pocket-buddy/services/api/migrations"
)

type User struct {
	ID                string     `gorm:"type:uuid;primaryKey" json:"id"`
	Email             string     `gorm:"uniqueIndex;not null" json:"email"`
	Name              string     `gorm:"not null;default:''" json:"name"`
	Currency          string     `gorm:"default:IDR" json:"currency"`
	Locale            string     `gorm:"default:id-ID" json:"locale"`
	OpeningBalance    int64      `gorm:"default:0" json:"openingBalance"`
	AccountType       string     `gorm:"not null;default:registered" json:"-"`
	DemoExpiresAt     *time.Time `json:"-"`
	DemoIdleExpiresAt *time.Time `json:"-"`
	DemoRevokedAt     *time.Time `json:"-"`
}
type Category struct {
	ID       string  `gorm:"type:uuid;primaryKey" json:"id"`
	UserID   string  `gorm:"type:uuid;index;not null" json:"-"`
	ParentID *string `gorm:"type:uuid" json:"parentId"`
	Name     string  `gorm:"not null" json:"name"`
	Kind     string  `gorm:"not null" json:"kind"`
}
type Transaction struct {
	Description     string    `json:"description"`
	ID              string    `gorm:"type:uuid;primaryKey" json:"id"`
	UserID          string    `gorm:"type:uuid;index;not null" json:"-"`
	CategoryID      *string   `gorm:"type:uuid" json:"categoryId"`
	Kind            string    `gorm:"not null" json:"kind"`
	Amount          int64     `gorm:"not null" json:"amount"`
	TransactionDate time.Time `gorm:"type:date;not null;index" json:"date"`
	Merchant        string    `json:"merchant"`
	Note            string    `json:"note"`
	CreatedAt       time.Time `json:"createdAt"`
}

func main() {
	if os.Getenv("APP_ENV") == "production" {
		if _, err := uuid.Parse(strings.TrimSpace(os.Getenv("LEGACY_SHARED_DEMO_USER_ID"))); err != nil {
			log.Fatal("production requires the verified UUID of the legacy shared demo account for exact retirement")
		}
		if !strings.HasPrefix(env("WEB_ORIGIN", ""), "https://") || env("COOKIE_SECURE", "") != "true" {
			log.Fatal("production requires an HTTPS WEB_ORIGIN and COOKIE_SECURE=true")
		}
		if !strings.Contains(env("DATABASE_URL", ""), "sslmode=require") && !strings.Contains(env("DATABASE_URL", ""), "sslmode=verify-full") {
			log.Fatal("production DATABASE_URL must require TLS")
		}
		if err := validateProductionMailConfig(); err != nil {
			log.Fatal(err)
		}
	}
	dsn := env("DATABASE_URL", "postgres://pocket_buddy:local_dev_only@localhost:5432/pocket_buddy?sslmode=disable")
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		log.Fatal("database connection failed")
	}
	if err := runMigrations(dsn); err != nil {
		log.Fatal("database migration failed")
	}
	if os.Getenv("APP_ENV") == "production" {
		if err := retireLegacyDemoAccount(db, strings.TrimSpace(os.Getenv("LEGACY_SHARED_DEMO_USER_ID"))); err != nil {
			log.Fatal("legacy shared demo retirement failed")
		}
	}
	limits, err := readDemoLimits()
	if err != nil {
		log.Fatal("demo limits configuration is invalid")
	}
	if err := configureDemoLimits(db, limits); err != nil {
		log.Fatal("demo limits could not be configured")
	}
	if !demoEnabled() {
		if err := revokeAllDemoSessions(db); err != nil {
			log.Fatal("demo access disablement failed")
		}
	}
	if err := cleanupExpiredDemos(db, time.Now().UTC()); err != nil {
		slog.Error("background operation failed", "operation", "demo_retention_cleanup")
	}

	startTransactionPurge(db)
	startAccountPurge(db)
	startDemoCleanup(db)

	// Request URLs can contain financial search terms; avoid access logs.
	r := gin.New()
	r.Use(gin.CustomRecovery(func(c *gin.Context, _ interface{}) {
		slog.Error("request failed unexpectedly", "request_id", c.GetString("request_id"), "route", c.FullPath())
		c.AbortWithStatus(http.StatusInternalServerError)
	}))
	r.Use(requestCorrelation())
	if err := r.SetTrustedProxies(nil); err != nil {
		log.Fatalf("disable proxy header trust until trusted proxies are configured: %v", err)
	}
	r.Use(apiSecurityHeaders(os.Getenv("APP_ENV") == "production"))
	corsConfig := cors.DefaultConfig()
	corsConfig.AllowOrigins = []string{env("WEB_ORIGIN", "http://localhost:3000")}
	corsConfig.AllowCredentials = true
	corsConfig.AllowMethods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"}
	corsConfig.AllowHeaders = []string{"Origin", "Content-Type", "Accept", "X-CSRF-Token"}
	r.Use(cors.New(corsConfig))
	r.GET("/api/live", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "pocket-buddy-api"}) })
	r.GET("/api/health", databaseReadiness(db))
	r.GET("/api/version", versionHandler())

	webOrigin := env("WEB_ORIGIN", "http://localhost:3000")
	secureCookies := env("COOKIE_SECURE", fmt.Sprintf("%t", strings.HasPrefix(webOrigin, "https://"))) == "true"
	registerAuthRoutes(r, db, webOrigin, secureCookies, publicRegistrationEnabled(), limits)
	registerProfileRoutes(r, db, webOrigin)
	if err := r.Run(":" + env("PORT", "8080")); err != nil {
		log.Fatal(err)
	}
}

func requestCorrelation() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := uuid.NewString()
		c.Set("request_id", requestID)
		c.Header("X-Request-ID", requestID)
		c.Next()
		if c.Writer.Status() >= http.StatusInternalServerError {
			slog.Error("http request failed", "request_id", requestID, "method", c.Request.Method, "route", c.FullPath(), "status", c.Writer.Status())
		}
	}
}

func versionHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		revision := os.Getenv("RENDER_GIT_COMMIT")
		if revision == "" {
			revision = "unknown"
		}
		c.JSON(http.StatusOK, gin.H{"revision": revision})
	}
}

func publicRegistrationEnabled() bool {
	value, configured := os.LookupEnv("PUBLIC_REGISTRATION_ENABLED")
	if !configured || strings.TrimSpace(value) == "" {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("APP_ENV"))) {
		case "", "development", "dev", "test":
			return true
		default:
			return false
		}
	}
	return strings.EqualFold(strings.TrimSpace(value), "true")
}

func databaseReadiness(db *gorm.DB) gin.HandlerFunc {
	return databaseReadinessWithPing(func(ctx context.Context) error {
		sqlDB, err := db.DB()
		if err != nil {
			return err
		}
		return sqlDB.PingContext(ctx)
	})
}

func databaseReadinessWithPing(ping func(context.Context) error) gin.HandlerFunc {
	var state struct {
		sync.Mutex
		checkedAt time.Time
		ready     bool
	}
	return func(c *gin.Context) {
		state.Lock()
		if state.checkedAt.IsZero() || time.Since(state.checkedAt) >= 5*time.Second {
			ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
			state.ready = ping(ctx) == nil
			cancel()
			state.checkedAt = time.Now()
		}
		ready := state.ready
		state.Unlock()
		if !ready {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not_ready", "service": "pocket-buddy-api"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ok", "service": "pocket-buddy-api"})
	}
}

func apiSecurityHeaders(production bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		header := c.Writer.Header()
		header.Set("Cache-Control", "no-store")
		header.Add("Vary", "Cookie")
		header.Add("Vary", "Authorization")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("X-Frame-Options", "DENY")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		header.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if production {
			header.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		c.Next()
	}
}

func env(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func runMigrations(dsn string) error {
	// The migration driver owns and closes its database handle. Use a separate
	// pool so closing the runner cannot close the application pool.
	migrationDB, err := sql.Open("pgx", dsn)
	if err != nil {
		return fmt.Errorf("open migration connection: %w", err)
	}
	// Do not let golang-migrate create its history table and apply 000001 to a
	// database created by the former AutoMigrate scaffold. Such a database
	// needs an explicit adoption review before any migration is recorded.
	if err := refuseUnversionedApplicationSchema(migrationDB); err != nil {
		migrationDB.Close()
		return err
	}
	driver, err := postgresmigrate.WithInstance(migrationDB, &postgresmigrate.Config{})
	if err != nil {
		migrationDB.Close()
		return fmt.Errorf("configure migration driver: %w", err)
	}
	source, err := iofs.New(migrationfiles.Files, ".")
	if err != nil {
		driver.Close()
		return fmt.Errorf("load database migrations: %w", err)
	}
	migrator, err := migrate.NewWithInstance("iofs", source, "postgres", driver)
	if err != nil {
		source.Close()
		driver.Close()
		return fmt.Errorf("configure database migrations: %w", err)
	}
	if err := migrator.Up(); err != nil && err != migrate.ErrNoChange {
		migrator.Close()
		return fmt.Errorf("apply database migrations: %w", err)
	}
	if sourceErr, dbErr := migrator.Close(); sourceErr != nil || dbErr != nil {
		return fmt.Errorf("close migration resources: source=%v database=%v", sourceErr, dbErr)
	}

	return nil
}

func refuseUnversionedApplicationSchema(db *sql.DB) error {
	var historyExists bool
	if err := db.QueryRow(`SELECT to_regclass('public.schema_migrations') IS NOT NULL`).Scan(&historyExists); err != nil {
		return fmt.Errorf("inspect migration history: %w", err)
	}
	var appTables int
	if err := db.QueryRow(`
		SELECT count(*)
		FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE'
		  AND table_name IN ('users', 'categories', 'transactions', 'budgets',
		                     'recurring_transactions', 'recurring_occurrences', 'sessions')
	`).Scan(&appTables); err != nil {
		return fmt.Errorf("inspect existing application tables: %w", err)
	}
	var historyHasRows bool
	if historyExists {
		if err := db.QueryRow(`SELECT EXISTS (SELECT 1 FROM public.schema_migrations)`).Scan(&historyHasRows); err != nil {
			return fmt.Errorf("inspect migration history contents: %w", err)
		}
	}
	if appTables > 0 && (!historyExists || !historyHasRows) {
		return fmt.Errorf("refusing to migrate an unversioned database containing %d Pocket Buddy table(s); back it up and follow docs/database-adoption.md before starting the API", appTables)
	}
	return nil
}

// Expired soft-deleted transactions are erased on startup and periodically
// while the API is running. Failed runs are retried on the next interval.
func startTransactionPurge(db *gorm.DB) {
	run := func() {
		if err := purgeExpiredTransactions(db, time.Now().UTC()); err != nil {
			slog.Error("background operation failed", "operation", "transaction_retention_cleanup")
		}
	}
	run()
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
}
