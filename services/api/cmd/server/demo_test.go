package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestDemoEnabledDefaultsOff(t *testing.T) {
	old, exists := os.LookupEnv("DEMO_ENABLED")
	t.Cleanup(func() {
		if exists {
			_ = os.Setenv("DEMO_ENABLED", old)
		} else {
			_ = os.Unsetenv("DEMO_ENABLED")
		}
	})
	_ = os.Unsetenv("DEMO_ENABLED")
	if demoEnabled() {
		t.Fatal("demo access must default to disabled")
	}
	_ = os.Setenv("DEMO_ENABLED", "true")
	if !demoEnabled() {
		t.Fatal("explicit true should enable demo access")
	}
	_ = os.Setenv("DEMO_ENABLED", "1")
	if demoEnabled() {
		t.Fatal("non-boolean values must remain disabled")
	}
}

func TestDemoLimitConfigurationDefaultsAndRejectsInvalid(t *testing.T) {
	names := []string{"DEMO_MAX_ACTIVE", "DEMO_MAX_DAILY", "DEMO_MAX_RETAINED", "DEMO_MAX_TRANSACTIONS", "DEMO_MAX_CATEGORIES", "DEMO_MAX_BUDGETS", "DEMO_MAX_RECURRING", "DEMO_MAX_OCCURRENCES", "DEMO_MAX_RESETS_PER_HOUR", "DEMO_MAX_PER_IP_PER_HOUR"}
	for _, name := range names {
		old, exists := os.LookupEnv(name)
		_ = os.Unsetenv(name)
		t.Cleanup(func() {
			if exists {
				_ = os.Setenv(name, old)
			} else {
				_ = os.Unsetenv(name)
			}
		})
	}
	limits, err := readDemoLimits()
	if err != nil || limits.Active != 25 || limits.Daily != 100 || limits.Retained != 150 || limits.Transactions != 100 || limits.Categories != 30 || limits.Budgets != 20 || limits.Recurring != 20 || limits.Occurrences != 100 || limits.ResetsPerHour != 3 || limits.PerIPPerHour != 5 {
		t.Fatalf("unexpected defaults: %+v, err=%v", limits, err)
	}
	_ = os.Setenv("DEMO_MAX_ACTIVE", "0")
	if _, err := readDemoLimits(); err == nil {
		t.Fatal("zero resource limits must be rejected")
	}
}

func TestDemoActivityExcludesPassiveSessionAndRecurringSync(t *testing.T) {
	for _, path := range []string{"/api/auth/me", "/api/recurring/sync", "/api/auth/logout"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", path, nil)
		if qualifyingDemoActivity(c) {
			t.Errorf("%s must not extend a demo idle deadline", path)
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/api/transactions", nil)
	if !qualifyingDemoActivity(c) {
		t.Fatal("authenticated user activity should extend idle deadline")
	}
}

func TestDemoProvisioningCapacityAndResetIntegration(t *testing.T) {
	dsn := testDatabaseURL(t)
	if err := runMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	t.Setenv("DEMO_ENABLED", "true")
	limits := demoLimits{Active: 1, Daily: 3, Retained: 3, Transactions: 1, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5}
	if err := configureDemoLimits(tx, limits); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	response := httptest.NewRecorder()
	ctx, engine := gin.CreateTestContext(response)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo", nil)
	if err := provisionDemo(tx, ctx, false, limits); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("provision status %d, error %v", response.Code, err)
	}
	var created struct {
		User struct {
			ID        string    `json:"id"`
			ExpiresAt time.Time `json:"expiresAt"`
		} `json:"user"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.User.ID == "" || time.Until(created.User.ExpiresAt) > demoLifetime || time.Until(created.User.ExpiresAt) < demoLifetime-time.Minute {
		t.Fatalf("invalid provisioned identity or expiry: %+v", created.User)
	}
	var categories, transactions, sessions int64
	if err := tx.Table("categories").Where("user_id=?", created.User.ID).Count(&categories).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("transactions").Where("user_id=?", created.User.ID).Count(&transactions).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("sessions").Where("user_id=?", created.User.ID).Count(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	if categories == 0 || transactions == 0 || sessions != 1 {
		t.Fatalf("provisioning was incomplete: categories=%d transactions=%d sessions=%d", categories, transactions, sessions)
	}
	var categoryID string
	if err := tx.Table("categories").Select("id").Where("user_id=?", created.User.ID).Take(&categoryID).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		insert := func(writeDB *gorm.DB) error {
			return writeDB.Exec("INSERT INTO transactions(id,user_id,category_id,kind,amount,transaction_date) VALUES(?,?,?,'expense',1,?)", uuid.NewString(), created.User.ID, categoryID, time.Now().UTC()).Error
		}
		var err error
		if i == 0 {
			err = insert(tx)
		} else {
			err = tx.Transaction(func(savepoint *gorm.DB) error { return insert(savepoint) })
		}
		if (i == 0 && err != nil) || (i == 1 && (err == nil || !strings.Contains(err.Error(), "demo_limit_transaction_writes"))) {
			t.Fatalf("transaction cumulative quota result %d: %v", i, err)
		}
	}
	other := gin.CreateTestContextOnly(httptest.NewRecorder(), engine)
	other.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo", nil)
	if err := provisionDemo(tx, other, false, limits); err != errDemoCapacity {
		t.Fatalf("second account crossed active cap: %v", err)
	}
	var user struct {
		Type    string    `gorm:"column:account_type"`
		Expires time.Time `gorm:"column:demo_expires_at"`
	}
	if err := tx.Table("users").Select("account_type,demo_expires_at").Where("id=?", created.User.ID).Take(&user).Error; err != nil {
		t.Fatal(err)
	}
	otherSession, _, err := newSession(tx, created.User.ID, time.Now().UTC().Add(demoInactivity))
	if err != nil {
		t.Fatal(err)
	}
	var currentSession struct{ ID string }
	if err := tx.Table("sessions").Select("id").Where("user_id=? AND token_hash<>''", created.User.ID).Order("created_at").Take(&currentSession).Error; err != nil {
		t.Fatal(err)
	}
	var beforeActivity time.Time
	if err := tx.Table("sessions").Select("last_activity_at").Where("id=?", currentSession.ID).Scan(&beforeActivity).Error; err != nil {
		t.Fatal(err)
	}
	base := created.User.ExpiresAt.Add(-demoLifetime)
	if err := persistDemoActivity(tx, created.User.ID, currentSession.ID, base.Add(30*time.Second), base.Add(30*time.Second+demoInactivity)); err != nil {
		t.Fatal(err)
	}
	var afterCoalesced time.Time
	if err := tx.Table("sessions").Select("last_activity_at").Where("id=?", currentSession.ID).Scan(&afterCoalesced).Error; err != nil {
		t.Fatal(err)
	}
	if !afterCoalesced.Equal(beforeActivity) {
		t.Fatal("demo activity wrote before the one-minute coalescing interval")
	}
	if err := persistDemoActivity(tx, created.User.ID, currentSession.ID, base.Add(65*time.Second), base.Add(65*time.Second+demoInactivity)); err != nil {
		t.Fatal(err)
	}
	var afterPersist time.Time
	if err := tx.Table("sessions").Select("last_activity_at").Where("id=?", currentSession.ID).Scan(&afterPersist).Error; err != nil {
		t.Fatal(err)
	}
	if !afterPersist.Equal(base.Add(65 * time.Second)) {
		t.Fatal("demo activity did not persist after the coalescing interval")
	}
	resetCtx := gin.CreateTestContextOnly(httptest.NewRecorder(), engine)
	resetCtx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo/reset", nil)
	resetCtx.Set("auth", authContext{UserID: created.User.ID, SessionID: currentSession.ID, AccountType: "demo"})
	demoReset(tx, limits)(resetCtx)
	if resetCtx.Writer.Status() != http.StatusOK {
		t.Fatalf("reset status %d", resetCtx.Writer.Status())
	}
	var after struct {
		Type    string    `gorm:"column:account_type"`
		Expires time.Time `gorm:"column:demo_expires_at"`
	}
	if err := tx.Table("users").Select("account_type,demo_expires_at").Where("id=?", created.User.ID).Take(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after.Type != "demo" || !after.Expires.Equal(user.Expires) {
		t.Fatal("manual reset changed account type or hard expiry")
	}
	var writeCount int
	if err := tx.Table("demo_usage").Select("transaction_writes").Where("user_id=?", created.User.ID).Scan(&writeCount).Error; err != nil || writeCount != 1 {
		t.Fatalf("reset changed cumulative resource budget: count=%d err=%v", writeCount, err)
	}
	if err := tx.Table("sessions").Where("id=?", currentSession.ID).Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("current session was not preserved: count=%d err=%v", sessions, err)
	}
	if err := tx.Table("sessions").Where("token_hash=?", secretHash(otherSession)).Count(&sessions).Error; err != nil || sessions != 0 {
		t.Fatalf("other session was not revoked: count=%d err=%v", sessions, err)
	}
}

func TestDemoCleanupDeletesOnlyExpiredDemoAccounts(t *testing.T) {
	dsn := testDatabaseURL(t)
	if err := runMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	demoID, registeredID := uuid.NewString(), uuid.NewString()
	if err := tx.Exec("INSERT INTO users (id,email,password_hash,account_type,demo_expires_at,demo_idle_expires_at) VALUES (?,?,?,'demo',?,?)", demoID, demoID+"@demo.invalid", "!", time.Now().UTC().Add(-time.Minute), time.Now().UTC().Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO users (id,email,password_hash) VALUES (?,?,?)", registeredID, registeredID+"@example.test", "!").Error; err != nil {
		t.Fatal(err)
	}
	if err := cleanupExpiredDemos(tx, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	var demos, registered int64
	if err := tx.Table("users").Where("id=?", demoID).Count(&demos).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("users").Where("id=?", registeredID).Count(&registered).Error; err != nil {
		t.Fatal(err)
	}
	if demos != 0 || registered != 1 {
		t.Fatalf("cleanup affected incorrect accounts: demo=%d registered=%d", demos, registered)
	}
}

func TestLegacyRetirementRevokesExactAccountAndPreservesRecords(t *testing.T) {
	dsn := testDatabaseURL(t)
	if err := runMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	userID, categoryID, transactionID := uuid.NewString(), uuid.NewString(), uuid.NewString()
	if err := tx.Exec("INSERT INTO users(id,email,password_hash) VALUES(?,?,?)", userID, userID+"@example.test", "synthetic").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO categories(id,user_id,name,kind) VALUES(?,?,?,?)", categoryID, userID, "Synthetic", "expense").Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO transactions(id,user_id,category_id,kind,amount,transaction_date) VALUES(?,?,?,?,?,?)", transactionID, userID, categoryID, "expense", 1, time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := newSession(tx, userID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := retireLegacyDemoAccount(tx, userID); err != nil {
		t.Fatal(err)
	}
	var accountType string
	if err := tx.Table("users").Select("account_type").Where("id=?", userID).Take(&accountType).Error; err != nil || accountType != "retired_demo" {
		t.Fatalf("account not safely retired: type=%q err=%v", accountType, err)
	}
	var sessions, transactions int64
	if err := tx.Table("sessions").Where("user_id=?", userID).Count(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Table("transactions").Where("id=?", transactionID).Count(&transactions).Error; err != nil {
		t.Fatal(err)
	}
	if sessions != 0 || transactions != 1 {
		t.Fatalf("retirement must revoke sessions and preserve data: sessions=%d transactions=%d", sessions, transactions)
	}
	if err := tx.Exec("DELETE FROM users WHERE id=?", userID).Error; err != nil {
		t.Fatal(err)
	}
	if err := retireLegacyDemoAccount(tx, userID); err != nil {
		t.Fatalf("retirement gate should remain idempotent after account purge: %v", err)
	}
}

func TestConcurrentDemoAdmissionRespectsGlobalActiveCap(t *testing.T) {
	dsn := testDatabaseURL(t)
	if err := runMigrations(dsn); err != nil {
		t.Fatal(err)
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("DEMO_ENABLED", "true")
	limits := demoLimits{Active: 1, Daily: 10, Retained: 10, Transactions: 100, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5}
	if err := configureDemoLimits(db, limits); err != nil {
		t.Fatal(err)
	}
	var created []string
	defer func() {
		if len(created) > 0 {
			_ = db.Exec("DELETE FROM users WHERE id IN ?", created).Error
		}
		_ = configureDemoLimits(db, demoLimits{Active: 25, Daily: 100, Retained: 150, Transactions: 100, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5})
		_ = db.Exec("DELETE FROM demo_daily_provisions WHERE utc_day=?", time.Now().UTC().Format("2006-01-02")).Error
	}()
	type result struct {
		err    error
		status int
		id     string
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		go func() {
			response := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(response)
			ctx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo", nil)
			<-start
			err := provisionDemo(db, ctx, false, limits)
			var body struct {
				User struct {
					ID string `json:"id"`
				} `json:"user"`
			}
			_ = json.Unmarshal(response.Body.Bytes(), &body)
			results <- result{err: err, status: response.Code, id: body.User.ID}
		}()
	}
	close(start)
	first, second := <-results, <-results
	successes := 0
	for _, current := range []result{first, second} {
		if current.err == nil && current.status == http.StatusCreated && current.id != "" {
			successes++
			created = append(created, current.id)
		} else if current.err != errDemoCapacity {
			t.Fatalf("unexpected concurrent admission result: status=%d err=%v", current.status, current.err)
		}
	}
	if successes != 1 {
		t.Fatalf("global admission lock allowed %d accounts, want 1", successes)
	}
}
