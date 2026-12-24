package main

import (
	"encoding/json"
	"errors"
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

func TestDemoLifecycleSettingsDefaultsAndRejectsUnsafeValues(t *testing.T) {
	names := []string{"DEMO_INACTIVITY_TIMEOUT", "DEMO_MAX_LIFETIME", "DEMO_ACTIVITY_PERSIST_INTERVAL", "DEMO_CLEANUP_INTERVAL"}
	for _, name := range names {
		t.Setenv(name, "")
	}
	settings, err := readDemoLifecycleSettings()
	if err != nil || settings != (demoLifecycleSettings{30 * time.Minute, 24 * time.Hour, time.Minute, time.Hour}) {
		t.Fatalf("unexpected lifecycle defaults: %+v err=%v", settings, err)
	}
	cases := []struct{ name, value string }{
		{"DEMO_INACTIVITY_TIMEOUT", "31m"}, {"DEMO_MAX_LIFETIME", "25h"},
		{"DEMO_ACTIVITY_PERSIST_INTERVAL", "61s"}, {"DEMO_CLEANUP_INTERVAL", "61m"},
		{"DEMO_INACTIVITY_TIMEOUT", "0s"}, {"DEMO_MAX_LIFETIME", "bad"},
	}
	for _, test := range cases {
		t.Setenv(test.name, test.value)
		if _, err := readDemoLifecycleSettings(); err == nil {
			t.Errorf("unsafe %s=%q was accepted", test.name, test.value)
		}
		t.Setenv(test.name, "")
	}
}

func TestLegacyRetirementConfigurationRequiresExplicitModeAndCorroboration(t *testing.T) {
	t.Setenv("LEGACY_SHARED_DEMO_RETIREMENT", "")
	t.Setenv("LEGACY_SHARED_DEMO_USER_ID", "")
	t.Setenv("LEGACY_SHARED_DEMO_EXPECTED_EMAIL", "")
	if _, err := readLegacyDemoRetirementConfig(); err == nil {
		t.Fatal("missing legacy retirement mode must fail closed")
	}
	t.Setenv("LEGACY_SHARED_DEMO_RETIREMENT", "not_present")
	if _, err := readLegacyDemoRetirementConfig(); err != nil {
		t.Fatalf("explicit no-legacy attestation rejected: %v", err)
	}
	t.Setenv("LEGACY_SHARED_DEMO_USER_ID", uuid.NewString())
	if _, err := readLegacyDemoRetirementConfig(); err == nil {
		t.Fatal("not_present mode must reject identity values")
	}
	t.Setenv("LEGACY_SHARED_DEMO_RETIREMENT", "required")
	if _, err := readLegacyDemoRetirementConfig(); err == nil {
		t.Fatal("required mode must require an identity marker")
	}
	t.Setenv("LEGACY_SHARED_DEMO_EXPECTED_EMAIL", "legacy@example.test")
	if _, err := readLegacyDemoRetirementConfig(); err != nil {
		t.Fatalf("verified retirement config rejected: %v", err)
	}
}

func TestCookiePolicyAttributes(t *testing.T) {
	for _, secure := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		setAuthCookies(c, "synthetic-session", "synthetic-csrf", secure, 30*time.Minute)
		cookies := w.Header().Values("Set-Cookie")
		if len(cookies) != 2 {
			t.Fatalf("secure=%t expected two cookies, got %d", secure, len(cookies))
		}
		session := cookies[0]
		csrf := cookies[1]
		for _, value := range []string{"Path=/", "Max-Age=1800", "SameSite=Strict", "HttpOnly"} {
			if !strings.Contains(session, value) {
				t.Errorf("session cookie missing %q: %s", value, session)
			}
		}
		if secure != strings.Contains(csrf, "Secure") || strings.Contains(csrf, "HttpOnly") || !strings.Contains(csrf, "SameSite=Strict") || !strings.Contains(csrf, "Path=/") {
			t.Errorf("CSRF cookie has inconsistent policy: %s", csrf)
		}
		if secure != strings.Contains(session, "Secure") || secure != strings.Contains(csrf, "Secure") {
			t.Errorf("secure cookie policy mismatch secure=%t session=%s csrf=%s", secure, session, csrf)
		}
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	clearAuthCookies(c, true)
	for _, cookie := range w.Header().Values("Set-Cookie") {
		if !strings.Contains(cookie, "Max-Age=0") || !strings.Contains(cookie, "SameSite=Strict") || !strings.Contains(cookie, "Secure") {
			t.Errorf("clearing cookie did not retain the common secure policy: %s", cookie)
		}
	}
}

func TestAuthenticationDatabaseOutageIsServiceUnavailable(t *testing.T) {
	db, err := gorm.Open(postgres.Open("postgres://synthetic:synthetic@127.0.0.1:1/pocket_buddy_test?sslmode=disable"), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(loadSession(db, true))
	r.GET("/protected", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "synthetic-token"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "auth_unavailable") {
		t.Fatalf("database outage was misclassified: status=%d body=%s", w.Code, w.Body.String())
	}
	t.Setenv("DEMO_ENABLED", "true")
	demo := gin.New()
	demo.Use(func(c *gin.Context) {
		deadline := time.Now().UTC().Add(time.Hour)
		c.Set("auth", authContext{UserID: uuid.NewString(), AccountType: "demo", SessionID: uuid.NewString(), DemoExpiresAt: &deadline})
		c.Next()
	}, demoLifecycle(db, true))
	demo.GET("/protected", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	w = httptest.NewRecorder()
	demo.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/protected", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "demo_unavailable") {
		t.Fatalf("lifecycle database outage was misclassified: status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestDemoActivityRequiresExplicitAuthorizedSignalAndRefreshesCookiesAfterPersistence(t *testing.T) {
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
	limits := demoLimits{Active: 25, Daily: 100, Retained: 150, Transactions: 100, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5}
	provisioned := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(provisioned)
	c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo", nil)
	if err := provisionDemo(db, c, true, limits); err != nil {
		t.Fatal(err)
	}
	cookies := provisioned.Result().Cookies()
	var sessionCookie, csrfCookie *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == sessionCookieName {
			sessionCookie = cookie
		}
		if cookie.Name == csrfCookieName {
			csrfCookie = cookie
		}
	}
	if sessionCookie == nil || csrfCookie == nil {
		t.Fatal("provisioning did not set both auth cookies")
	}
	var userID, sessionID string
	if err := db.Table("sessions").Select("user_id").Where("token_hash=?", secretHash(sessionCookie.Value)).Take(&userID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table("sessions").Select("id").Where("token_hash=?", secretHash(sessionCookie.Value)).Take(&sessionID).Error; err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Exec("DELETE FROM users WHERE id=?", userID).Error }()
	prior := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Microsecond)
	if err := db.Exec("UPDATE sessions SET last_activity_at=? WHERE id=?", prior, sessionID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE users SET demo_idle_expires_at=? WHERE id=?", time.Now().UTC().Add(20*time.Minute), userID).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.Use(loadSession(db, true), demoLifecycle(db, true))
	r.POST("/api/auth/demo/activity", requireOrigin("http://web.test"), requireCSRF(), demoUserActivity(db, true))
	r.POST("/api/test-write", requireOrigin("http://web.test"), requireCSRF(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	r.GET("/api/test-poll", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.GET("/api/test-forbidden", func(c *gin.Context) { c.AbortWithStatus(http.StatusForbidden) })
	request := func(method, path, csrf string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(sessionCookie)
		req.AddCookie(csrfCookie)
		if method != http.MethodGet {
			req.Header.Set("Origin", "http://web.test")
		}
		if csrf != "" {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		r.ServeHTTP(w, req)
		return w
	}
	if w := request(http.MethodPost, "/api/test-write", ""); w.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status=%d", w.Code)
	}
	var current time.Time
	readActivity := func() time.Time {
		if err := db.Table("sessions").Select("last_activity_at").Where("id=?", sessionID).Scan(&current).Error; err != nil {
			t.Fatal(err)
		}
		return current
	}
	if !readActivity().Equal(prior) {
		t.Fatal("CSRF-rejected request extended demo activity")
	}
	if got := request(http.MethodPost, "/api/auth/demo/activity", ""); len(got.Result().Cookies()) != 0 {
		t.Fatal("CSRF-rejected activity signal refreshed cookies")
	}
	if w := request(http.MethodGet, "/api/test-poll", ""); w.Code != http.StatusOK {
		t.Fatalf("passive poll status=%d", w.Code)
	}
	if !readActivity().Equal(prior) {
		t.Fatal("passive polling extended demo activity")
	}
	if w := request(http.MethodPost, "/api/unknown", csrfCookie.Value); w.Code != http.StatusNotFound {
		t.Fatalf("invalid route status=%d", w.Code)
	}
	if !readActivity().Equal(prior) {
		t.Fatal("invalid route extended demo activity")
	}
	forbidden := request(http.MethodGet, "/api/test-forbidden", "")
	if forbidden.Code != http.StatusForbidden || len(forbidden.Result().Cookies()) != 0 || !readActivity().Equal(prior) {
		t.Fatalf("forbidden request extended activity or refreshed cookies: status=%d", forbidden.Code)
	}
	w := request(http.MethodPost, "/api/auth/demo/activity", csrfCookie.Value)
	if w.Code != http.StatusNoContent {
		t.Fatalf("valid activity status=%d body=%s", w.Code, w.Body.String())
	}
	if !readActivity().After(prior) {
		t.Fatal("authorized activity signal did not extend activity")
	}
	setCookies := w.Result().Cookies()
	if len(setCookies) != 2 || !setCookies[0].Secure || !setCookies[0].HttpOnly || setCookies[0].SameSite != http.SameSiteStrictMode || !setCookies[1].Secure || setCookies[1].HttpOnly || setCookies[1].SameSite != http.SameSiteStrictMode || setCookies[0].Path != "/" || setCookies[1].Path != "/" || setCookies[0].Domain != "" || setCookies[1].Domain != "" || setCookies[0].MaxAge < int(demoInactivity.Seconds())-2 || setCookies[0].MaxAge > int(demoInactivity.Seconds()) || setCookies[1].MaxAge != setCookies[0].MaxAge {
		t.Fatalf("activity refresh cookie policy mismatch: %+v", setCookies)
	}
	if got := request(http.MethodPost, "/api/auth/demo/activity", csrfCookie.Value); got.Code != http.StatusNoContent || len(got.Result().Cookies()) != 0 {
		t.Fatalf("coalesced activity unexpectedly refreshed cookies: status=%d cookies=%v", got.Code, got.Result().Cookies())
	}
	resetWriter := httptest.NewRecorder()
	resetCtx := gin.CreateTestContextOnly(resetWriter, r)
	resetCtx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo/reset", nil)
	resetCtx.Request.AddCookie(sessionCookie)
	resetCtx.Request.AddCookie(csrfCookie)
	resetCtx.Set("auth", authContext{UserID: userID, SessionID: sessionID, AccountType: "demo"})
	demoReset(db, limits, true)(resetCtx)
	if resetWriter.Code != http.StatusOK {
		t.Fatalf("reset status=%d body=%s", resetWriter.Code, resetWriter.Body.String())
	}
	resetCookies := resetWriter.Result().Cookies()
	if len(resetCookies) != 2 || !resetCookies[0].Secure || !resetCookies[0].HttpOnly || resetCookies[0].SameSite != http.SameSiteStrictMode || !resetCookies[1].Secure || resetCookies[1].HttpOnly || resetCookies[1].SameSite != http.SameSiteStrictMode {
		t.Fatalf("reset cookie policy mismatch: %+v", resetCookies)
	}
	if err := db.Exec("UPDATE users SET demo_expires_at=? WHERE id=?", time.Now().UTC().Add(-time.Second), userID).Error; err != nil {
		t.Fatal(err)
	}
	expired := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/test-poll", nil)
	req.AddCookie(sessionCookie)
	req.AddCookie(csrfCookie)
	r.ServeHTTP(expired, req)
	if expired.Code != http.StatusUnauthorized || !strings.Contains(expired.Body.String(), "demo_expired") {
		t.Fatalf("expiry response status=%d body=%s", expired.Code, expired.Body.String())
	}
	expiredCookies := expired.Result().Cookies()
	if len(expiredCookies) != 2 || !expiredCookies[0].Secure || !expiredCookies[0].HttpOnly || expiredCookies[0].SameSite != http.SameSiteStrictMode || !expiredCookies[1].Secure || expiredCookies[1].HttpOnly || expiredCookies[1].SameSite != http.SameSiteStrictMode {
		t.Fatalf("expiry cookie clearing policy mismatch: %+v", expiredCookies)
	}
	logoutWriter := httptest.NewRecorder()
	logoutCtx := gin.CreateTestContextOnly(logoutWriter, r)
	logoutCtx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	logoutCtx.Request.AddCookie(sessionCookie)
	logoutCtx.Set("auth", authContext{UserID: userID, SessionID: sessionID, AccountType: "demo"})
	logout(db, true)(logoutCtx)
	logoutCookies := logoutWriter.Result().Cookies()
	if len(logoutCookies) != 2 || !logoutCookies[0].Secure || !logoutCookies[0].HttpOnly || logoutCookies[0].SameSite != http.SameSiteStrictMode || !logoutCookies[1].Secure || logoutCookies[1].HttpOnly || logoutCookies[1].SameSite != http.SameSiteStrictMode {
		t.Fatalf("logout cookie clearing policy mismatch: %+v", logoutCookies)
	}
}

func TestDemoActivityCoalescingShortCircuitsBeforeDatabaseTransaction(t *testing.T) {
	db, err := gorm.Open(postgres.Open("host=127.0.0.1 port=1 user=invalid dbname=invalid sslmode=disable"), &gorm.Config{DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	updated, err := persistDemoActivityIfDue(db, uuid.NewString(), uuid.NewString(), now.Add(-30*time.Second), now, now.Add(demoInactivity))
	if err != nil || updated {
		t.Fatalf("coalesced activity reached database: updated=%v err=%v", updated, err)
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
	if updated, err := persistDemoActivityIfDue(tx, created.User.ID, currentSession.ID, beforeActivity, base.Add(30*time.Second), base.Add(30*time.Second+demoInactivity)); err != nil || updated {
		t.Fatal(err)
	}
	var afterCoalesced time.Time
	if err := tx.Table("sessions").Select("last_activity_at").Where("id=?", currentSession.ID).Scan(&afterCoalesced).Error; err != nil {
		t.Fatal(err)
	}
	if !afterCoalesced.Equal(beforeActivity) {
		t.Fatal("demo activity wrote before the one-minute coalescing interval")
	}
	if updated, err := persistDemoActivityIfDue(tx, created.User.ID, currentSession.ID, afterCoalesced, base.Add(65*time.Second), base.Add(65*time.Second+demoInactivity)); err != nil || !updated {
		t.Fatal(err)
	}
	var afterPersist time.Time
	if err := tx.Table("sessions").Select("last_activity_at").Where("id=?", currentSession.ID).Scan(&afterPersist).Error; err != nil {
		t.Fatal(err)
	}
	if !afterPersist.Equal(base.Add(65 * time.Second).Truncate(time.Microsecond)) {
		t.Fatal("demo activity did not persist after the coalescing interval")
	}
	resetCtx := gin.CreateTestContextOnly(httptest.NewRecorder(), engine)
	resetCtx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo/reset", nil)
	resetCtx.Set("auth", authContext{UserID: created.User.ID, SessionID: currentSession.ID, AccountType: "demo"})
	for _, age := range []time.Duration{30 * time.Minute, 20 * time.Minute, 10 * time.Minute} {
		if err := tx.Exec("INSERT INTO demo_reset_events(user_id,reset_at) VALUES (?,?)", created.User.ID, time.Now().UTC().Add(-age)).Error; err != nil {
			t.Fatal(err)
		}
	}
	demoReset(tx, limits)(resetCtx)
	if resetCtx.Writer.Status() != http.StatusTooManyRequests {
		t.Fatalf("fourth reset in rolling hour status=%d, want 429", resetCtx.Writer.Status())
	}
	if err := tx.Exec("DELETE FROM demo_reset_events WHERE user_id=?", created.User.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.Exec("INSERT INTO demo_reset_events(user_id,reset_at) VALUES (?,?),(?,?),(?,?)", created.User.ID, time.Now().UTC().Add(-61*time.Minute), created.User.ID, time.Now().UTC().Add(-2*time.Minute), created.User.ID, time.Now().UTC().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	resetCtx = gin.CreateTestContextOnly(httptest.NewRecorder(), engine)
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
	if err := retireLegacyDemoAccountVerified(tx, userID, "wrong@example.test"); err == nil {
		t.Fatal("incorrect identity marker must not retire a registered account")
	}
	var beforeRetirement string
	if err := tx.Table("users").Select("account_type").Where("id=?", userID).Take(&beforeRetirement).Error; err != nil || beforeRetirement != "registered" {
		t.Fatalf("mismatched retirement identity changed the account: %s err=%v", beforeRetirement, err)
	}
	if err := retireLegacyDemoAccountVerified(tx, userID, userID+"@example.test"); err != nil {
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
	if err := retireLegacyDemoAccountVerified(tx, userID, userID+"@example.test"); err != nil {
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

func TestConcurrentDemoResetsRevokeStaleSessionsBeforeMutation(t *testing.T) {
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
	limits := demoLimits{Active: 25, Daily: 100, Retained: 150, Transactions: 100, Categories: 30, Budgets: 20, Recurring: 20, Occurrences: 100, ResetsPerHour: 3, PerIPPerHour: 5}
	response := httptest.NewRecorder()
	ctx, engine := gin.CreateTestContext(response)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo", nil)
	if err := provisionDemo(db, ctx, false, limits); err != nil || response.Code != http.StatusCreated {
		t.Fatalf("provision failed: %v status=%d", err, response.Code)
	}
	var body struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	userID := body.User.ID
	defer func() { _ = db.Exec("DELETE FROM users WHERE id=?", userID).Error }()
	newSessionID := func() string {
		token, _, err := newSession(db, userID, time.Now().UTC().Add(demoInactivity))
		if err != nil {
			t.Fatal(err)
		}
		var id string
		if err := db.Table("sessions").Select("id").Where("user_id=? AND token_hash=?", userID, secretHash(token)).Take(&id).Error; err != nil {
			t.Fatal(err)
		}
		return id
	}
	sessionA, sessionB := newSessionID(), newSessionID()
	type resetResult struct {
		status  int
		session string
	}
	start := make(chan struct{})
	results := make(chan resetResult, 2)
	for _, sessionID := range []string{sessionA, sessionB} {
		go func(id string) {
			w := httptest.NewRecorder()
			c := gin.CreateTestContextOnly(w, engine)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/auth/demo/reset", nil)
			c.Set("auth", authContext{UserID: userID, SessionID: id, AccountType: "demo"})
			<-start
			demoReset(db, limits)(c)
			results <- resetResult{w.Code, id}
		}(sessionID)
	}
	close(start)
	r1, r2 := <-results, <-results
	if !((r1.status == http.StatusOK && r2.status == http.StatusUnauthorized) || (r2.status == http.StatusOK && r1.status == http.StatusUnauthorized)) {
		t.Fatalf("concurrent resets did not preserve exactly one authenticated session: %+v %+v", r1, r2)
	}
	winningSession := r1.session
	if r1.status != http.StatusOK {
		winningSession = r2.session
	}
	staleSession := r1.session
	if staleSession == winningSession {
		staleSession = r2.session
	}
	// Hold the account lock as reset would. The stale request waits, then must
	// observe its session was revoked before it can insert a financial record.
	resetLock := db.Begin()
	if resetLock.Error != nil {
		t.Fatal(resetLock.Error)
	}
	if err := resetLock.Raw("SELECT id FROM users WHERE id=? FOR UPDATE", userID).Scan(new(string)).Error; err != nil {
		t.Fatal(err)
	}
	mutationResult := make(chan error, 1)
	go func() {
		mutationResult <- db.Transaction(func(tx *gorm.DB) error {
			if err := lockCategoryChanges(tx, userID, staleSession); err != nil {
				return err
			}
			return tx.Exec("INSERT INTO transactions(id,user_id,kind,amount,transaction_date) VALUES(?,?, 'expense',1,?)", uuid.NewString(), userID, time.Now().UTC()).Error
		})
	}()
	time.Sleep(75 * time.Millisecond)
	if err := resetLock.Exec("DELETE FROM sessions WHERE id=? AND user_id=?", staleSession, userID).Error; err != nil {
		t.Fatal(err)
	}
	if err := resetLock.Commit().Error; err != nil {
		t.Fatal(err)
	}
	if err := <-mutationResult; !errors.Is(err, errDemoExpired) {
		t.Fatalf("stale request was not rejected after acquiring account lock: %v", err)
	}
	var transactions int64
	if err := db.Table("transactions").Where("user_id=?", userID).Count(&transactions).Error; err != nil {
		t.Fatal(err)
	}
	if transactions != 10 {
		t.Fatalf("stale request mutated the reset dataset: transactions=%d want seed count 10", transactions)
	}
	if _, _, err := newSession(db, userID, time.Now().UTC().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
}
