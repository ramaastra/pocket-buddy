package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func mockHTTPResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func TestBrevoAuthMailRequest(t *testing.T) {
	client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.URL.Path != "/send" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("api-key") != "synthetic-brevo-key" {
			t.Error("Brevo API key header missing")
		}
		if r.Header.Get("content-type") != "application/json" || r.Header.Get("accept") != "application/json" {
			t.Error("JSON request headers missing")
		}
		var message brevoTransactionalEmail
		if err := json.NewDecoder(r.Body).Decode(&message); err != nil {
			t.Errorf("decode Brevo request: %v", err)
		}
		if message.Sender.Email != "sender@example.test" || message.Sender.Name != "Pocket Buddy" || len(message.To) != 1 || message.To[0].Email != "person@example.test" {
			t.Errorf("unexpected sender or recipient: %#v", message)
		}
		if message.Subject != "Verify your Pocket Buddy email" || !strings.Contains(message.TextContent, "https://pocket-buddy.example/verify-email#token=synthetic-token") {
			t.Errorf("verification content missing or malformed: %#v", message)
		}
		if message.ContactPixelTrackingConsent {
			t.Error("open tracking consent must default to false")
		}
		if strings.Contains(message.TextContent, "synthetic-brevo-key") {
			t.Error("API key leaked into email body")
		}
		return mockHTTPResponse(http.StatusCreated, `{"messageId":"synthetic-id"}`), nil
	})}
	err := sendBrevoAuthMailRequest("person@example.test", "verify", "synthetic-token", "https://pocket-buddy.example", "synthetic-brevo-key", "sender@example.test", "Pocket Buddy", client, "https://brevo.example/send")
	if err != nil {
		t.Fatalf("sendBrevoAuthMailRequest() error = %v", err)
	}
}

func TestBrevoAuthMailProviderFailuresAreSafe(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			client := &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
				return mockHTTPResponse(status, "sensitive provider response with synthetic-brevo-key and person@example.test"), nil
			})}
			err := sendBrevoAuthMailRequest("person@example.test", "reset", "synthetic-token", "https://pocket-buddy.example", "synthetic-brevo-key", "sender@example.test", "Pocket Buddy", client, "https://brevo.example/send")
			if err == nil || strings.Contains(err.Error(), "synthetic-brevo-key") || strings.Contains(err.Error(), "person@example.test") || strings.Contains(err.Error(), "sensitive provider response") {
				t.Fatalf("unsafe provider error: %v", err)
			}
		})
	}
}

func TestBrevoAuthMailTimeoutAndTransportFailure(t *testing.T) {
	client := &http.Client{Timeout: 10 * time.Millisecond, Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	err := sendBrevoAuthMailRequest("person@example.test", "verify", "synthetic-token", "https://pocket-buddy.example", "synthetic-brevo-key", "sender@example.test", "Pocket Buddy", client, "https://brevo.example/send")
	if err == nil || err.Error() != "Brevo send request failed" {
		t.Fatalf("timeout error = %v", err)
	}
	client = &http.Client{Timeout: time.Second, Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
		return nil, errors.New("synthetic transport failure")
	})}
	err = sendBrevoAuthMailRequest("person@example.test", "verify", "synthetic-token", "https://pocket-buddy.example", "synthetic-brevo-key", "sender@example.test", "Pocket Buddy", client, "https://brevo.example/send")
	if err == nil || err.Error() != "Brevo send request failed" {
		t.Fatalf("transport failure error = %v", err)
	}
}

func TestValidateProductionMailConfig(t *testing.T) {
	t.Setenv("BREVO_API_KEY", "synthetic-brevo-key")
	t.Setenv("BREVO_SENDER_EMAIL", "sender@example.test")
	t.Setenv("BREVO_SENDER_NAME", "Pocket Buddy")
	t.Setenv("GMAIL_CLIENT_ID", "synthetic-client-id")
	t.Setenv("GMAIL_CLIENT_SECRET", "synthetic-client-secret")
	t.Setenv("GMAIL_REFRESH_TOKEN", "synthetic-refresh-token")
	t.Setenv("GMAIL_SENDER_EMAIL", "sender@gmail.test")
	for _, test := range []struct {
		provider string
		wantErr  bool
	}{
		{"brevo", false},
		{"gmail_api", false},
		{"mailpit", true},
		{"unknown", true},
	} {
		t.Setenv("MAIL_PROVIDER", test.provider)
		err := validateProductionMailConfig()
		if (err != nil) != test.wantErr {
			t.Errorf("provider %q: error = %v, wantErr %t", test.provider, err, test.wantErr)
		}
	}
	t.Setenv("MAIL_PROVIDER", "brevo")
	t.Setenv("BREVO_API_KEY", " ")
	if err := validateProductionMailConfig(); err == nil {
		t.Fatal("missing Brevo API key accepted")
	}
}

func TestSharedDemoBlocksWritesButAllowsPreviewAndLogout(t *testing.T) {
	t.Setenv("DEMO_ACCOUNT_EMAIL", "demo@example.test")
	for _, test := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/api/transactions", http.StatusForbidden},
		{http.MethodDelete, "/api/auth/account", http.StatusForbidden},
		{http.MethodPost, "/api/transactions/extract", http.StatusNoContent},
		{http.MethodPost, "/api/auth/logout", http.StatusNoContent},
	} {
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("auth", authContext{Email: "demo@example.test"}); c.Next() }, protectDemoWrites())
		r.Any("/*path", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		response := httptest.NewRecorder()
		r.ServeHTTP(response, httptest.NewRequest(test.method, test.path, nil))
		if response.Code != test.want {
			t.Errorf("%s %s: got %d, want %d", test.method, test.path, response.Code, test.want)
		}
	}
}

func TestLocalAuthMailUsesFragmentAndRejectsExternalHost(t *testing.T) {
	t.Setenv("MAILPIT_HOST", "example.com")
	if err := sendLocalAuthMail("person@example.test", "verify", "test-secret", "http://localhost:3000"); err == nil {
		t.Fatal("external mail host accepted")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listener unavailable: %v", err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	t.Setenv("MAILPIT_HOST", "127.0.0.1")
	t.Setenv("MAILPIT_PORT", port)
	messages := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			messages <- ""
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		fmt.Fprint(conn, "220 mailpit\r\n")
		var body strings.Builder
		inData := false
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				messages <- body.String()
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					fmt.Fprint(conn, "250 accepted\r\n")
				} else {
					body.WriteString(line)
				}
				continue
			}
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"), strings.HasPrefix(line, "MAIL"), strings.HasPrefix(line, "RCPT"):
				fmt.Fprint(conn, "250 OK\r\n")
			case strings.HasPrefix(line, "DATA"):
				inData = true
				fmt.Fprint(conn, "354 send\r\n")
			case strings.HasPrefix(line, "QUIT"):
				fmt.Fprint(conn, "221 bye\r\n")
				messages <- body.String()
				return
			default:
				fmt.Fprint(conn, "500 unknown\r\n")
			}
		}
	}()
	if err := sendLocalAuthMail("person@example.test", "verify", "test-secret", "http://localhost:3000"); err != nil {
		t.Fatal(err)
	}
	body := <-messages
	if !strings.Contains(body, "http://localhost:3000/verify-email#token=test-secret") {
		t.Fatalf("verification link missing fragment: %q", body)
	}
	t.Setenv("MAILPIT_HOST", "example.com")
	if err := sendLocalAuthMail("person@example.test", "verify", "test-secret", "http://localhost:3000"); err == nil {
		t.Fatal("external mail host accepted")
	}
	if err := sendLocalAuthMail("person@example.test\r\nBcc: other@example.test", "verify", "test-secret", "http://localhost:3000"); err == nil {
		t.Fatal("invalid recipient accepted")
	}
}
