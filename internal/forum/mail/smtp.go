package mail

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"mime"
	"mime/multipart"
	"net"
	stdmail "net/mail"
	"net/smtp"
	"net/textproto"
	"net/url"
	"os"
	"strings"
	"time"
)

type Mailer struct {
	address, host, from string
	fromName            string
	username, password  string
	implicitTLS         bool
}

func FromEnvironment() *Mailer {
	endpoint, err := url.Parse(os.Getenv("NEXTBUF_SMTP_URL"))
	if err != nil || endpoint.Hostname() == "" || endpoint.Port() == "" ||
		(endpoint.Scheme != "smtp" && endpoint.Scheme != "smtps") || endpoint.User != nil ||
		endpoint.Path != "" || endpoint.ForceQuery || endpoint.RawQuery != "" || endpoint.Fragment != "" {
		return nil
	}
	from := os.Getenv("NEXTBUF_SMTP_FROM")
	address, err := stdmail.ParseAddress(from)
	if err != nil || address.Address != from {
		return nil
	}
	username := os.Getenv("NEXTBUF_SMTP_USER")
	password := os.Getenv("NEXTBUF_SMTP_PASSWORD")
	if (username == "") != (password == "") {
		return nil
	}
	return &Mailer{address: endpoint.Host, host: endpoint.Hostname(), from: from,
		username: username, password: password, implicitTLS: endpoint.Scheme == "smtps"}
}

type Message struct {
	Subject, Text, HTML string
}

func (mailer Mailer) Send(ctx context.Context, recipient string, message Message) error {
	bodyBytes, err := mailer.message(recipient, message)
	if err != nil {
		return errors.New("message format")
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	tlsConfig := &tls.Config{ServerName: mailer.host, MinVersion: tls.VersionTLS12}
	var conn net.Conn
	if mailer.implicitTLS {
		conn, err = (&tls.Dialer{Config: tlsConfig}).DialContext(ctx, "tcp", mailer.address)
	} else {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", mailer.address)
	}
	if err != nil {
		return errors.New("connect")
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return errors.New("connection deadline")
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, mailer.host)
	if err != nil {
		return errors.New("smtp greeting")
	}
	defer client.Close()
	if !mailer.implicitTLS {
		if err := client.StartTLS(tlsConfig); err != nil {
			return errors.New("starttls")
		}
	}
	if mailer.username != "" {
		if err := client.Auth(smtp.PlainAuth("", mailer.username, mailer.password, mailer.host)); err != nil {
			return errors.New("smtp authentication")
		}
	}
	if err := client.Mail(mailer.from); err != nil {
		return errors.New("smtp sender")
	}
	if err := client.Rcpt(recipient); err != nil {
		return errors.New("smtp recipient")
	}
	body, err := client.Data()
	if err != nil {
		return errors.New("smtp data")
	}
	if _, err := body.Write(bodyBytes); err != nil {
		return errors.New("smtp write message")
	}
	if err := body.Close(); err != nil {
		return errors.New("smtp accept message")
	}
	return nil
}

func (mailer Mailer) message(recipient string, message Message) ([]byte, error) {
	if !ValidMailbox(recipient) || strings.ContainsAny(message.Subject, "\r\n") {
		return nil, errors.New("invalid mail header")
	}
	var out bytes.Buffer
	parts := multipart.NewWriter(&out)
	from := stdmail.Address{Name: mailer.fromName, Address: mailer.from}
	out.WriteString("From: " + from.String() + "\r\nTo: " + recipient + "\r\nDate: " + time.Now().Format(time.RFC1123Z) +
		"\r\nSubject: " + mime.BEncoding.Encode("UTF-8", message.Subject) +
		"\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"" + parts.Boundary() + "\"\r\n\r\n")
	for _, content := range []struct{ format, body string }{{"plain", message.Text}, {"html", message.HTML}} {
		if content.body == "" {
			continue
		}
		part, err := parts.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {"text/" + content.format + "; charset=UTF-8"},
			"Content-Transfer-Encoding": {"base64"},
		})
		if err != nil {
			return nil, err
		}
		canonical := strings.ReplaceAll(strings.ReplaceAll(content.body, "\r\n", "\n"), "\n", "\r\n")
		encoded := base64.StdEncoding.EncodeToString([]byte(canonical))
		for len(encoded) > 0 {
			size := min(76, len(encoded))
			if _, err := part.Write([]byte(encoded[:size] + "\r\n")); err != nil {
				return nil, err
			}
			encoded = encoded[size:]
		}
	}
	if err := parts.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type Settings struct {
	Enabled  bool   `json:"enabled"`
	Host     string `json:"host"`
	Port     string `json:"port"`
	Security string `json:"security"`
	Username string `json:"username"`
	From     string `json:"from"`
	FromName string `json:"from_name"`
}

func (settings Settings) Mailer(secret string) *Mailer {
	if !settings.Enabled {
		return nil
	}
	return &Mailer{address: net.JoinHostPort(settings.Host, settings.Port), host: settings.Host,
		from: settings.From, fromName: settings.FromName, username: settings.Username,
		password: secret, implicitTLS: settings.Security == "tls"}
}

func ValidMailbox(value string) bool {
	if len(value) > 254 || strings.ContainsFunc(value, func(r rune) bool { return r < 33 || r > 126 }) {
		return false
	}
	address, err := stdmail.ParseAddress(value)
	return err == nil && address.Address == value
}
