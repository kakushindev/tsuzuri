// Package mail sends Tsuzuri's emails (PRD AUTH-1 password reset and
// invitations, EDT-6 mentions): SMTP in production, a log or memory sender
// for development and tests.
package mail

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/smtp"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Message is a plain-text email.
type Message struct {
	To, Subject, Text string
	// HTML, when set, is sent as the alternative part next to Text.
	HTML string `json:",omitempty"`
}

// Sender delivers messages.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// FromEnv builds the sender: EMAIL_TRANSPORT=smtp (with EMAIL_SMTP_HOST,
// EMAIL_SMTP_PORT, EMAIL_SMTP_USER, EMAIL_SMTP_PASSWORD, EMAIL_FROM), or
// "log" for development, which only records that a message was sent.
func FromEnv(env func(string) string, log func(Message)) (Sender, error) {
	switch env("EMAIL_TRANSPORT") {
	case "", "log":
		return LogSender{Log: log}, nil
	case "file":
		// Development and tests: each message as a JSON file in EMAIL_FILE_DIR.
		dir := env("EMAIL_FILE_DIR")
		if dir == "" {
			return nil, errors.New("EMAIL_TRANSPORT=file needs EMAIL_FILE_DIR")
		}
		return FileSender{Dir: dir}, nil
	case "smtp":
		s := &SMTP{Host: env("EMAIL_SMTP_HOST"), Port: env("EMAIL_SMTP_PORT"), User: env("EMAIL_SMTP_USER"),
			Password: env("EMAIL_SMTP_PASSWORD"), From: env("EMAIL_FROM")}
		if s.Host == "" || s.From == "" {
			return nil, errors.New("EMAIL_TRANSPORT=smtp needs EMAIL_SMTP_HOST and EMAIL_FROM")
		}
		if s.Port == "" {
			s.Port = "587"
		}
		return s, nil
	}
	return nil, fmt.Errorf("EMAIL_TRANSPORT %q: use smtp or log", env("EMAIL_TRANSPORT"))
}

// LogSender reports messages without their bodies (they carry one-time links).
type LogSender struct{ Log func(Message) }

func (l LogSender) Send(_ context.Context, m Message) error {
	if l.Log != nil {
		l.Log(Message{To: m.To, Subject: m.Subject})
	}
	return nil
}

// FileSender writes each message to a JSON file (development mail catcher).
type FileSender struct{ Dir string }

func (f FileSender) Send(_ context.Context, m Message) error {
	if err := os.MkdirAll(f.Dir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(filepath.Join(f.Dir, fmt.Sprintf("%d.json", time.Now().UnixNano())), b, 0o600)
}

// Memory keeps messages, for tests.
type Memory struct {
	mu   sync.Mutex
	sent []Message
}

func (m *Memory) Send(_ context.Context, msg Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

func (m *Memory) Sent() []Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Message(nil), m.sent...)
}

// SMTP sends through a relay with STARTTLS (port 587) or implicit TLS (465).
type SMTP struct{ Host, Port, User, Password, From string }

func (s *SMTP) Send(ctx context.Context, m Message) error {
	if strings.ContainsAny(m.To, "\r\n") || strings.ContainsAny(m.Subject, "\r\n") {
		return errors.New("mail: header injection")
	}
	addr := net.JoinHostPort(s.Host, s.Port)
	d := net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if s.Port == "465" {
		conn, err = tls.DialWithDialer(&d, "tcp", addr, &tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if ok, _ := c.Extension("STARTTLS"); ok && s.Port != "465" {
		if err := c.StartTLS(&tls.Config{ServerName: s.Host, MinVersion: tls.VersionTLS12}); err != nil {
			return err
		}
	}
	if s.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Password, s.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(s.From); err != nil {
		return err
	}
	if err := c.Rcpt(m.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	head := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nDate: %s\r\n",
		s.From, m.To, mime.QEncoding.Encode("utf-8", m.Subject), time.Now().Format(time.RFC1123Z))
	crlf := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n") }
	var body string
	if m.HTML == "" {
		body = head + "Content-Type: text/plain; charset=utf-8\r\n\r\n" + crlf(m.Text)
	} else {
		boundary := fmt.Sprintf("tsuzuri-%d", time.Now().UnixNano())
		body = head + "Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n\r\n" +
			"--" + boundary + "\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + crlf(m.Text) + "\r\n" +
			"--" + boundary + "\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + crlf(m.HTML) + "\r\n" +
			"--" + boundary + "--\r\n"
	}
	if _, err := w.Write([]byte(body)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
