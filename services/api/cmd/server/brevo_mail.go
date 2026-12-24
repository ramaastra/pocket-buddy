package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"time"
)

const brevoTransactionalEmailURL = "https://api.brevo.com/v3/smtp/email"

type brevoTransactionalEmail struct {
	Sender struct {
		Email string `json:"email"`
		Name  string `json:"name"`
	} `json:"sender"`
	To []struct {
		Email string `json:"email"`
	} `json:"to"`
	Subject                     string `json:"subject"`
	TextContent                 string `json:"textContent"`
	ContactPixelTrackingConsent bool   `json:"contactPixelTrackingConsent"`
}

func sendBrevoAuthMail(email, purpose, token, origin string) error {
	if err := validateAuthMail(email, purpose, token, origin); err != nil {
		return err
	}
	apiKey := strings.TrimSpace(os.Getenv("BREVO_API_KEY"))
	senderEmail := strings.TrimSpace(os.Getenv("BREVO_SENDER_EMAIL"))
	senderName := strings.TrimSpace(env("BREVO_SENDER_NAME", "Pocket Buddy"))
	if err := validateBrevoConfig(apiKey, senderEmail, senderName); err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return sendBrevoAuthMailRequest(email, purpose, token, origin, apiKey, senderEmail, senderName, client, brevoTransactionalEmailURL)
}

func sendBrevoAuthMailRequest(email, purpose, token, origin, apiKey, senderEmail, senderName string, client *http.Client, endpoint string) error {
	if err := validateAuthMail(email, purpose, token, origin); err != nil {
		return err
	}
	if err := validateBrevoConfig(apiKey, senderEmail, senderName); err != nil {
		return err
	}
	if client == nil {
		return errors.New("Brevo email client is not configured")
	}

	path, subject, action := "/verify-email", "Verify your Pocket Buddy email", "verify your email"
	if purpose == "reset" {
		path, subject, action = "/reset-password", "Reset your Pocket Buddy password", "reset your password"
	}
	message := brevoTransactionalEmail{Subject: subject, TextContent: "Hello,\n\nUse this link to " + action + ": " + origin + path + "#token=" + token + "\n\nThis link expires in one hour.\n"}
	message.Sender.Email = senderEmail
	message.Sender.Name = senderName
	message.To = append(message.To, struct {
		Email string `json:"email"`
	}{Email: email})
	message.ContactPixelTrackingConsent = false
	body, err := json.Marshal(message)
	if err != nil {
		return errors.New("Brevo message could not be encoded")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return errors.New("Brevo request could not be created")
	}
	req.Header.Set("accept", "application/json")
	req.Header.Set("api-key", apiKey)
	req.Header.Set("content-type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("Brevo send request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		// Do not include response bodies: providers may echo recipient or message data.
		return errors.New("Brevo rejected message")
	}
	return nil
}

func validateBrevoConfig(apiKey, senderEmail, senderName string) error {
	if strings.TrimSpace(apiKey) == "" {
		return errors.New("Brevo API key is not configured")
	}
	if !validMailAddress(senderEmail) || strings.ContainsAny(senderName, "\r\n") || strings.TrimSpace(senderName) == "" {
		return errors.New("Brevo sender is not configured correctly")
	}
	return nil
}

func validateProductionMailConfig() error {
	switch env("MAIL_PROVIDER", "") {
	case "brevo":
		return validateBrevoConfig(os.Getenv("BREVO_API_KEY"), os.Getenv("BREVO_SENDER_EMAIL"), env("BREVO_SENDER_NAME", "Pocket Buddy"))
	case "gmail_api":
		if strings.TrimSpace(os.Getenv("GMAIL_CLIENT_ID")) == "" || strings.TrimSpace(os.Getenv("GMAIL_CLIENT_SECRET")) == "" || strings.TrimSpace(os.Getenv("GMAIL_REFRESH_TOKEN")) == "" || !validMailAddress(strings.TrimSpace(os.Getenv("GMAIL_SENDER_EMAIL"))) {
			return errors.New("Gmail API mail is not configured correctly")
		}
		return nil
	case "mailpit":
		return errors.New("production requires Brevo or Gmail API; Mailpit is local only")
	default:
		return errors.New("production requires MAIL_PROVIDER=brevo or MAIL_PROVIDER=gmail_api")
	}
}

func validMailAddress(value string) bool {
	address, err := mail.ParseAddress(value)
	return err == nil && address.Address == value && !strings.ContainsAny(value, "\r\n")
}
