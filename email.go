package main

import (
	"crypto/tls"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/smtp"
	"strings"
	"time"
)

// SMTPConfig holds SMTP server configuration for sending emails.
type SMTPConfig struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string
	BaseURL  string
}

// Enabled returns true if SMTP is configured.
func (cfg SMTPConfig) Enabled() bool {
	return cfg.Host != ""
}

// Reserve capacity before spawning, so reset responses do not wait on SMTP
// and an outage cannot accumulate an unbounded queue of goroutines.
var mailDispatchSlots = make(chan struct{}, 8)

func queueEmail(send func() error) bool {
	select {
	case mailDispatchSlots <- struct{}{}:
	default:
		return false
	}
	go func() {
		defer func() { <-mailDispatchSlots }()
		if err := send(); err != nil {
			slog.Error("email delivery failed", "error", err)
		}
	}()
	return true
}

var mailSlots = make(chan struct{}, 8)

// sendEmail sends an HTML email via SMTP.
func sendEmail(cfg SMTPConfig, to, subject, body string) error {
	select {
	case mailSlots <- struct{}{}:
		defer func() { <-mailSlots }()
	default:
		return fmt.Errorf("email service busy")
	}
	for _, header := range []string{cfg.From, to, subject} {
		if strings.ContainsAny(header, "\r\n") {
			return fmt.Errorf("invalid email header")
		}
	}
	addr := net.JoinHostPort(cfg.Host, cfg.Port)

	msg := strings.Join([]string{
		"From: " + cfg.From,
		"To: " + to,
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/html; charset=UTF-8",
		"",
		body,
	}, "\r\n")

	var auth smtp.Auth
	if cfg.Username != "" {
		auth = smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
	}

	conn, err := net.DialTimeout("tcp", addr, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// SendVerificationEmail sends an email verification link.
func SendVerificationEmail(cfg SMTPConfig, toEmail, token string) error {
	link := cfg.BaseURL + "/verify-email?token=" + token
	body := fmt.Sprintf(`<p>Welcome to Nanolytica!</p>
<p>Please verify your email by clicking the link below:</p>
<p><a href="%s">Verify Email</a></p>
<p>Or copy this URL into your browser:<br>%s</p>
<p><strong>Important:</strong> Your account will be automatically deleted if you don't verify your email within 1 hour of registration.</p>`, link, link)

	return sendEmail(cfg, toEmail, "Verify your Nanolytica email", body)
}

// SendPasswordResetEmail sends a password reset link.
func SendPasswordResetEmail(cfg SMTPConfig, toEmail, token string) error {
	link := cfg.BaseURL + "/reset-password?token=" + token
	body := fmt.Sprintf(`<p>You requested a password reset for your Nanolytica account.</p>
<p>Click the link below to set a new password:</p>
<p><a href="%s">Reset Password</a></p>
<p>Or copy this URL into your browser:<br>%s</p>
<p>This link expires in 1 hour. If you didn't request this, you can ignore this email.</p>`, link, link)

	return sendEmail(cfg, toEmail, "Reset your Nanolytica password", body)
}

// SendRegistrationCode sends a one-time code; signup completes in the requesting browser.
func SendRegistrationCode(cfg SMTPConfig, email, code string) error {
	body := fmt.Sprintf(`<p>Your Nanolytica verification code is:</p><p style="font-size:32px;font-weight:bold;letter-spacing:6px">%s</p><p>Enter this code in the browser where you started signing up. It expires in 10 minutes.</p><p>Your account is only created after you enter this code. If you did not request it, ignore this email.</p>`, code)
	return sendEmail(cfg, email, "Your Nanolytica verification code", body)
}

// SendTeamInvitationEmail escapes all user-authored content in the email.
func SendTeamInvitationEmail(cfg SMTPConfig, email, team, role, token string) error {
	label := "Read only"
	if role == TeamFull {
		label = "Full access"
	}
	link := html.EscapeString(strings.TrimRight(cfg.BaseURL, "/") + "/invite?token=" + token)
	body := fmt.Sprintf(`<p>You have been invited to join <strong>%s</strong> on Nanolytica with <strong>%s</strong> access.</p><p>This includes all current and future sites in the team.</p><p><a href="%s">Review invitation</a></p><p>Sign in or register with this email address, then accept the invitation. This link expires in seven days.</p>`, html.EscapeString(team), label, link)
	return sendEmail(cfg, email, "Your Nanolytica team invitation", body)
}
