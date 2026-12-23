package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestPublicRegistrationEnvironmentDefault(t *testing.T) {
	t.Setenv("PUBLIC_REGISTRATION_ENABLED", "")
	t.Setenv("APP_ENV", "production")
	if publicRegistrationEnabled() {
		t.Fatal("registration must default off in production")
	}
	t.Setenv("APP_ENV", "development")
	if !publicRegistrationEnabled() {
		t.Fatal("registration must remain enabled by default in development")
	}
	t.Setenv("APP_ENV", "staging")
	if publicRegistrationEnabled() {
		t.Fatal("registration must default off in unknown environments")
	}
	t.Setenv("PUBLIC_REGISTRATION_ENABLED", "false")
	if publicRegistrationEnabled() {
		t.Fatal("explicit false must disable registration")
	}
	t.Setenv("PUBLIC_REGISTRATION_ENABLED", "true")
	if !publicRegistrationEnabled() {
		t.Fatal("explicit true must enable registration")
	}
}

func TestDisabledRegistrationIsEnforcedByAPI(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	registerAuthRoutes(r, nil, "https://web.example.test", true, false)
	config := httptest.NewRecorder()
	r.ServeHTTP(config, httptest.NewRequest(http.MethodGet, "/api/auth/config", nil))
	if config.Code != http.StatusOK || !strings.Contains(config.Body.String(), `"publicRegistrationEnabled":false`) {
		t.Fatalf("unexpected config: %d %s", config.Code, config.Body.String())
	}
	request := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{"email":"synthetic@example.test","name":"Synthetic"}`))
	request.Header.Set("Origin", "https://web.example.test")
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	r.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden || !strings.Contains(response.Body.String(), "temporarily unavailable") {
		t.Fatalf("unexpected disabled response: %d %s", response.Code, response.Body.String())
	}
}

func TestDatabaseReadinessIsBoundedAndDoesNotExposeErrors(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/health", databaseReadinessWithPing(func(ctx context.Context) error {
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > 2100*time.Millisecond {
			t.Fatal("readiness check is not bounded")
		}
		return context.DeadlineExceeded
	}))
	response := httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
	if response.Code != http.StatusServiceUnavailable || strings.Contains(response.Body.String(), "DeadlineExceeded") {
		t.Fatalf("unsafe readiness response: %d %s", response.Code, response.Body.String())
	}
}

func TestDatabaseReadinessReportsHealthyDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	calls := 0
	r := gin.New()
	r.GET("/health", databaseReadinessWithPing(func(context.Context) error { calls++; return nil }))
	for range 2 {
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/health", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("unexpected readiness response: %d", response.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("expected cached readiness result, got %d pings", calls)
	}
}

func TestAPIResponseHeadersPreventSensitiveCaching(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(apiSecurityHeaders(true))
	r.GET("/account", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"balance": 100}) })
	response := httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/account", nil))
	for name, value := range map[string]string{"Cache-Control": "no-store", "X-Content-Type-Options": "nosniff", "X-Frame-Options": "DENY", "Referrer-Policy": "no-referrer", "Permissions-Policy": "camera=(), microphone=(), geolocation=()", "Strict-Transport-Security": "max-age=31536000; includeSubDomains"} {
		if got := response.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
	vary := strings.Join(response.Header().Values("Vary"), ", ")
	if !strings.Contains(vary, "Cookie") || !strings.Contains(vary, "Authorization") {
		t.Fatalf("authentication context missing from Vary: %q", vary)
	}
}

func TestForwardingHeadersCannotBypassIPRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	key := "forwarding-test:192.0.2.44"
	authAttempts.Lock()
	delete(authAttempts.byIP, key)
	authAttempts.Unlock()
	t.Cleanup(func() { authAttempts.Lock(); delete(authAttempts.byIP, key); authAttempts.Unlock() })
	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.GET("/ip", authRateLimitFor("forwarding-test", 1), func(c *gin.Context) { c.String(http.StatusOK, c.ClientIP()) })
	for index, forwarded := range []string{"198.51.100.77", "203.0.113.99"} {
		request := httptest.NewRequest(http.MethodGet, "/ip", nil)
		request.RemoteAddr = "192.0.2.44:12345"
		request.Header.Set("X-Forwarded-For", forwarded)
		request.Header.Set("X-Real-IP", forwarded)
		request.Header.Set("CF-Connecting-IP", forwarded)
		response := httptest.NewRecorder()
		r.ServeHTTP(response, request)
		if index == 0 && (response.Code != http.StatusOK || response.Body.String() != "192.0.2.44") {
			t.Fatalf("unexpected first response: %d %q", response.Code, response.Body.String())
		}
		if index == 1 && response.Code != http.StatusTooManyRequests {
			t.Fatalf("forwarded IP bypassed rate limit: %d", response.Code)
		}
	}
}

func TestVersionEndpointExposesOnlyRenderRevision(t *testing.T) {
	t.Setenv("RENDER_GIT_COMMIT", "0123456789abcdef0123456789abcdef01234567")
	r := gin.New()
	r.GET("/api/version", versionHandler())
	response := httptest.NewRecorder()
	r.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/version", nil))
	var payload map[string]string
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &payload) != nil || payload["revision"] != "0123456789abcdef0123456789abcdef01234567" || len(payload) != 1 {
		t.Fatalf("unexpected version response: %d %s", response.Code, response.Body.String())
	}
}

func TestRequestsReceiveServerGeneratedCorrelationID(t *testing.T) {
	r := gin.New()
	r.Use(requestCorrelation())
	r.GET("/private/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/private/synthetic-id", nil)
	request.Header.Set("X-Request-ID", "attacker-controlled")
	r.ServeHTTP(response, request)
	if response.Code != http.StatusNoContent || response.Header().Get("X-Request-ID") == "" || response.Header().Get("X-Request-ID") == "attacker-controlled" {
		t.Fatalf("request correlation ID was not replaced: %d %q", response.Code, response.Header().Get("X-Request-ID"))
	}
}
