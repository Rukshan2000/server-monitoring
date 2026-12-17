package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var phoneRE = regexp.MustCompile(`^\+?[0-9][0-9 -]{7,18}[0-9]$`)

const (
	sendTimeout = 15 * time.Second
	maxAttempts = 8
)

type channelConfig struct {
	// email
	Host     string   `json:"host,omitempty"`
	Port     int      `json:"port,omitempty"`
	Username string   `json:"username,omitempty"`
	Password string   `json:"password,omitempty"`
	From     string   `json:"from,omitempty"`
	To       []string `json:"to,omitempty"`
	// telegram
	BotToken string `json:"bot_token,omitempty"`
	ChatID   string `json:"chat_id,omitempty"`
	// whatsapp: numbers go in To, with country code (+94...)
	// slack
	WebhookURL string `json:"webhook_url,omitempty"`
}

func (c channelConfig) validate(kind string) error {
	switch kind {
	case "email":
		if c.Host == "" || c.Port < 1 || c.Port > 65535 || len(c.To) == 0 || len(c.To) > 20 {
			return errors.New("host, port and 1 to 20 recipients are required")
		}
		for _, addr := range append([]string{c.From}, c.To...) {
			if a, err := mail.ParseAddress(addr); err != nil || a.Address != addr {
				return errors.New("invalid email address")
			}
		}
	case "telegram":
		if c.BotToken == "" || c.ChatID == "" || strings.ContainsAny(c.BotToken, "/?# \r\n") {
			return errors.New("bot token and chat id are required")
		}
	case "slack":
		if !strings.HasPrefix(c.WebhookURL, "https://hooks.slack.com/") {
			return errors.New("webhook URL must start with https://hooks.slack.com/")
		}
	case "whatsapp":
		if len(c.To) > 50 {
			return errors.New("at most 50 numbers; manage people under WhatsApp recipients")
		}
		for _, n := range c.To {
			if !phoneRE.MatchString(n) {
				return errors.New("invalid WhatsApp number " + n + ": use the country code, e.g. +94771234567")
			}
		}
	default:
		return errors.New("kind must be email, telegram, slack or whatsapp")
	}
	return nil
}

// seal encrypts with AES-256-GCM, prefixing the nonce.
func seal(key, plain []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	rand.Read(nonce)
	return gcm.Seal(nonce, nonce, plain, nil), nil
}

func open(key, sealed []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < gcm.NonceSize() {
		return nil, errors.New("corrupt secret")
	}
	return gcm.Open(nil, sealed[:gcm.NonceSize()], sealed[gcm.NonceSize():], nil)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("SECRET_KEY is not configured")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// send delivers one message. Errors never include tokens or webhook URLs.
func (a *API) send(ctx context.Context, kind string, c channelConfig, subject, body string) error {
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	switch kind {
	case "email":
		return sendEmail(ctx, c, subject, body)
	case "telegram":
		base := a.TelegramURL
		if base == "" {
			base = "https://api.telegram.org"
		}
		return postJSON(ctx, base+"/bot"+c.BotToken+"/sendMessage", map[string]string{"chat_id": c.ChatID, "text": subject + "\n" + body})
	case "whatsapp":
		var errs []error
		for _, n := range c.To {
			if _, err := a.whatsapp(ctx, http.MethodPost, "/send", map[string]string{"to": n, "text": "*" + subject + "*\n" + body}); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", n, err))
			}
		}
		return errors.Join(errs...)
	case "slack":
		return postJSON(ctx, c.WebhookURL, map[string]string{"text": "*" + subject + "*\n" + body})
	}
	return errors.New("unknown channel kind")
}

func postJSON(ctx context.Context, target string, payload any) error {
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(b))
	if err != nil {
		return errors.New("invalid address")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // drops the URL, which holds the secret
		}
		return err
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 4<<10))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("service returned %d", res.StatusCode)
	}
	return nil
}

// sendEmail uses implicit TLS on port 465 and STARTTLS elsewhere. Passwords are never sent unencrypted.
func sendEmail(ctx context.Context, c channelConfig, subject, body string) error {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(c.Host, strconv.Itoa(c.Port)))
	if err != nil {
		return err
	}
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	tlsConfig := &tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}
	if c.Port == 465 {
		conn = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(conn, c.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok && c.Port != 465 {
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if c.Username != "" {
		// PlainAuth itself refuses unencrypted connections to anything but localhost.
		if err := client.Auth(smtp.PlainAuth("", c.Username, c.Password, c.Host)); err != nil {
			return err
		}
	}
	if err := client.Mail(c.From); err != nil {
		return err
	}
	for _, to := range c.To {
		if err := client.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	clean := strings.NewReplacer("\r", " ", "\n", " ").Replace
	fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		c.From, strings.Join(c.To, ", "), mime.QEncoding.Encode("utf-8", clean(subject)), time.Now().Format(time.RFC1123Z), body)
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// Notify delivers due notifications, retrying failures with growing delays.
func (a *API) Notify(ctx context.Context) error {
	type pending struct {
		ID       int64
		Kind     string
		Attempts int
		Summary  string
		Severity string
		Server   string
		Channel  string
		Config   []byte
	}
	rows, _ := a.DB.Query(ctx, `SELECT n.id, n.kind, n.attempts, e.summary, e.severity, COALESCE(s.name, ''), c.kind, c.config_encrypted
		FROM alert_notifications n JOIN alert_events e ON e.id = n.event_id JOIN notification_channels c ON c.id = n.channel_id
		LEFT JOIN servers s ON s.id = e.server_id
		WHERE n.sent_at IS NULL AND n.attempts < $1 AND n.next_attempt_at <= now() AND c.enabled ORDER BY n.id LIMIT 20`, maxAttempts)
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[pending])
	if err != nil {
		return err
	}
	for _, p := range due {
		var cfg channelConfig
		plain, err := open(a.SecretKey, p.Config)
		if err == nil {
			err = json.Unmarshal(plain, &cfg)
		}
		if err == nil {
			state := strings.ToUpper(p.Severity)
			if p.Kind == "recovery" {
				state = "RECOVERED"
			}
			subject := "[" + state + "] " + strings.TrimSpace(p.Server+" "+p.Summary)
			if p.Severity == "info" {
				subject = "[LOGIN] " + p.Server
			}
			if p.Channel == "whatsapp" {
				var nums []string
				if nums, err = a.recipientNumbers(ctx, p.Severity, p.Kind); err == nil {
					cfg.To = withRecipients(cfg.To, nums)
				}
			}
			if err == nil {
				err = a.send(ctx, p.Channel, cfg, subject, p.Summary)
			}
		}
		if err == nil {
			_, err = a.DB.Exec(ctx, `UPDATE alert_notifications SET sent_at = now(), attempts = attempts + 1, last_error = NULL WHERE id = $1`, p.ID)
		} else {
			_, err = a.DB.Exec(ctx, `UPDATE alert_notifications SET attempts = attempts + 1, last_error = $2,
				next_attempt_at = now() + make_interval(secs => $3) WHERE id = $1`, p.ID, err.Error(), 30<<p.Attempts)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// HTTP ------------------------------------------------------------------------

// Stored secrets are never returned.
func (a *API) listChannels(w http.ResponseWriter, r *http.Request, _ user) {
	a.queryJSON(w, r, `SELECT c.id, c.name, c.kind, c.enabled, c.min_severity,
		(SELECT last_error FROM alert_notifications WHERE channel_id = c.id ORDER BY id DESC LIMIT 1) AS last_error
		FROM notification_channels c ORDER BY c.name`)
}

// saveChannel creates a channel or updates one. Omitting config on update keeps the stored secrets.
func (a *API) saveChannel(w http.ResponseWriter, r *http.Request, u user) {
	var in struct {
		Name        string
		Kind        string
		Enabled     bool
		MinSeverity string `json:"min_severity"`
		Config      *channelConfig
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name == "" || len(in.Name) > 100 {
		fail(w, http.StatusBadRequest, "name must be 1 to 100 characters")
		return
	}
	var sealed []byte
	if in.Config != nil {
		if err := in.Config.validate(in.Kind); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		plain, _ := json.Marshal(in.Config)
		var err error
		if sealed, err = seal(a.SecretKey, plain); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
	} else if r.PathValue("id") == "" {
		fail(w, http.StatusBadRequest, "config is required")
		return
	}
	a.change(w, r, u, "channel.save", func(ctx context.Context, tx pgx.Tx) (string, any, error) {
		if r.PathValue("id") == "" {
			_, err := tx.Exec(ctx, `INSERT INTO notification_channels (name, kind, enabled, min_severity, config_encrypted) VALUES ($1, $2, $3, $4, $5)`,
				in.Name, in.Kind, in.Enabled, in.MinSeverity, sealed)
			return in.Name, nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return "", nil, err
		}
		// The kind cannot change, so stored secrets always match it.
		return in.Name, nil, affected(tx.Exec(ctx, `UPDATE notification_channels SET name = $2, enabled = $3, min_severity = $4,
			config_encrypted = COALESCE($5, config_encrypted) WHERE id = $1 AND kind = $6`, id, in.Name, in.Enabled, in.MinSeverity, sealed, in.Kind))
	})
}

func (a *API) testChannel(w http.ResponseWriter, r *http.Request, _ user) {
	id, err := pathID(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var kind string
	var sealed []byte
	if err := a.DB.QueryRow(r.Context(), `SELECT kind, config_encrypted FROM notification_channels WHERE id = $1`, id).Scan(&kind, &sealed); err != nil {
		writeError(w, err)
		return
	}
	var cfg channelConfig
	plain, err := open(a.SecretKey, sealed)
	if err == nil {
		err = json.Unmarshal(plain, &cfg)
	}
	if err == nil && kind == "whatsapp" { // a test goes to everyone who is enabled, whatever they subscribed to
		var rows pgx.Rows
		if rows, err = a.DB.Query(r.Context(), `SELECT number FROM whatsapp_recipients WHERE enabled`); err == nil {
			var nums []string
			if nums, err = pgx.CollectRows(rows, pgx.RowTo[string]); err == nil {
				cfg.To = withRecipients(cfg.To, nums)
			}
		}
	}
	if err == nil {
		err = a.send(r.Context(), kind, cfg, "Test notification", "Your monitoring platform can reach this channel.")
	}
	if err != nil {
		fail(w, http.StatusBadGateway, "delivery failed: "+err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// whatsapp calls the whatsapp-web.js sidecar (see /whatsapp). It returns the JSON body on success.
func (a *API) whatsapp(ctx context.Context, method, path string, payload any) ([]byte, error) {
	if a.WhatsAppURL == "" {
		return nil, errors.New("WhatsApp is not configured on this server")
	}
	var body io.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.WhatsAppURL+path, body)
	if err != nil {
		return nil, errors.New("invalid WhatsApp service address")
	}
	req.Header.Set("Authorization", "Bearer "+a.WhatsAppToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, errors.New("WhatsApp service is unreachable")
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode/100 != 2 {
		var e struct{ Error string }
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("WhatsApp service returned %d", res.StatusCode)
	}
	return out, nil
}

// whatsappStatus tells the dashboard whether the bot number is linked, or gives the QR code to link it.
func (a *API) whatsappStatus(w http.ResponseWriter, r *http.Request, _ user) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	out, err := a.whatsapp(ctx, http.MethodGet, "/status", nil)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(out)
}
