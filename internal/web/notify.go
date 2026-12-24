package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"regexp"
	"strings"
	"time"

	"netration/internal/store"
)

const alertSetting = "alerts"

// Alerts is where warnings are sent.
type Alerts struct {
	TelegramToken, TelegramChat          string
	SMTPHost, SMTPPort, SMTPUser, SMTPPw string
	From, To                             string
}

func (c Alerts) telegram() bool { return c.TelegramToken != "" && c.TelegramChat != "" }
func (c Alerts) email() bool    { return c.SMTPHost != "" && c.From != "" && c.To != "" }

var telegramToken = regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`)

func (a *Admin) alertConfig(ctx context.Context) (Alerts, error) {
	var c Alerts
	v, err := a.Sessions.Store.Setting(ctx, alertSetting)
	if errors.Is(err, store.ErrNotFound) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(v), &c)
}

const telegramAPI = "https://api.telegram.org"

// send delivers text on every configured channel.
func (a *Admin) send(ctx context.Context, c Alerts, text string) error {
	var errs []error
	if c.telegram() {
		base := a.TelegramAPI
		if base == "" {
			base = telegramAPI
		}
		req, err := http.NewRequestWithContext(ctx, "POST", base+"/bot"+c.TelegramToken+"/sendMessage",
			strings.NewReader(url.Values{"chat_id": {c.TelegramChat}, "text": {text}}.Encode()))
		if err != nil {
			return errors.New("telegram: the token is not valid")
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		client := http.Client{Timeout: 15 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			// The error would repeat the address, which holds the token.
			errs = append(errs, errors.New("telegram: could not connect"))
		} else {
			io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
			res.Body.Close()
			if res.StatusCode != http.StatusOK {
				errs = append(errs, fmt.Errorf("telegram: refused (%s): check the token and chat ID", res.Status))
			}
		}
	}
	if c.email() {
		if err := sendMail(ctx, c, "NetRation alert", text); err != nil {
			errs = append(errs, fmt.Errorf("email: %w", err))
		}
	}
	return errors.Join(errs...)
}

// sendMail uses STARTTLS. The password is never sent without it.
func sendMail(ctx context.Context, c Alerts, subject, text string) error {
	d := net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(c.SMTPHost, c.SMTPPort))
	if err != nil {
		return err
	}
	conn.SetDeadline(time.Now().Add(30 * time.Second))
	client, err := smtp.NewClient(conn, c.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: c.SMTPHost}); err != nil {
			return err
		}
	}
	if c.SMTPUser != "" {
		if err := client.Auth(smtp.PlainAuth("", c.SMTPUser, c.SMTPPw, c.SMTPHost)); err != nil {
			return err
		}
	}
	if err := client.Mail(c.From); err != nil {
		return err
	}
	if err := client.Rcpt(c.To); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	// The addresses were parsed when saved, so they cannot add headers.
	fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n",
		c.From, c.To, subject, time.Now().Format(time.RFC1123Z), strings.ReplaceAll(text, "\n", "\r\n"))
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

var digits = regexp.MustCompile(`\d+`)

// notifier remembers what has been sent, so each problem is reported once for
// as long as it lasts.
type notifier struct {
	sent    map[string]bool
	waiting []string // one-off messages not yet delivered
}

// watch runs one round of checks and sends what is new.
func (a *Admin) watch(ctx context.Context, n *notifier) {
	if outage := a.checkLink(ctx); outage > 0 {
		n.waiting = append(n.waiting, fmt.Sprintf("The internet was unreachable for about %s.", outage.Round(time.Minute)))
	}
	c, err := a.alertConfig(ctx)
	if err == nil {
		a.warnUsers(ctx, c)
	}
	if err != nil || (!c.telegram() && !c.email()) {
		n.waiting = nil
		return
	}
	problems := append(a.alerts(ctx), a.watchAlerts(ctx)...)
	current := map[string]bool{}
	var fresh []string
	for _, p := range problems {
		// Counts change while the problem stays the same; dates do not repeat.
		key := p
		if !strings.HasPrefix(p, "Watched ") {
			key = digits.ReplaceAllString(p, "#")
		}
		current[key] = true
		if !n.sent[key] {
			fresh = append(fresh, p)
		}
	}
	text := append(append([]string{}, n.waiting...), fresh...)
	if len(text) > 0 {
		if err := a.send(ctx, c, strings.Join(text, "\n")); err != nil {
			slog.Warn("could not send alerts", "err", err)
			return // try again next time
		}
	}
	n.sent, n.waiting = current, nil
}

// Watch checks the server every minute and sends alerts until ctx ends.
func (a *Admin) Watch(ctx context.Context) {
	var n notifier
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		a.watch(ctx, &n)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (a *Admin) alertsPage(w http.ResponseWriter, r *http.Request) {
	c, err := a.alertConfig(r.Context())
	if err != nil {
		fail(w, err)
		return
	}
	// Secrets are not put back into the page.
	a.page(w, r, "alerts.html", "Alerts", map[string]any{"C": c, "HasToken": c.TelegramToken != "",
		"HasPassword": c.SMTPPw != "", "Enabled": c.telegram() || c.email(), "Sent": r.URL.Query().Get("sent") != ""})
}

func (a *Admin) saveAlerts(r *http.Request) error {
	old, err := a.alertConfig(r.Context())
	if err != nil {
		return err
	}
	field := func(name string) string { return strings.TrimSpace(r.PostFormValue(name)) }
	c := Alerts{TelegramToken: field("telegram_token"), TelegramChat: field("telegram_chat"),
		SMTPHost: field("smtp_host"), SMTPPort: field("smtp_port"), SMTPUser: field("smtp_user"),
		SMTPPw: r.PostFormValue("smtp_password"), From: field("from"), To: field("to")}
	// An empty secret keeps the saved one, but never for a different server.
	if c.TelegramToken == "" && c.TelegramChat != "" {
		c.TelegramToken = old.TelegramToken
	}
	if c.SMTPPw == "" && c.SMTPHost == old.SMTPHost && c.SMTPUser == old.SMTPUser {
		c.SMTPPw = old.SMTPPw
	}
	if c.SMTPPort == "" {
		c.SMTPPort = "587"
	}
	if c.TelegramToken != "" && !telegramToken.MatchString(c.TelegramToken) {
		return errors.New("that does not look like a Telegram bot token")
	}
	if c.SMTPHost != "" {
		for _, address := range []*string{&c.From, &c.To} {
			parsed, err := mail.ParseAddress(*address)
			if err != nil {
				return errors.New("enter the sender and recipient email addresses")
			}
			*address = parsed.Address
		}
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return a.Sessions.Store.SetSetting(r.Context(), alertSetting, string(data))
}

// postAlerts saves the channels or sends a test. It does not use action, which
// would log the form with its token.
func (a *Admin) postAlerts(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	err := a.confirm(r)
	what, to := "save alert settings", "/admin/alerts"
	if err == nil && r.PostFormValue("test") != "" {
		what, to = "send a test alert", "/admin/alerts?sent=1"
		var c Alerts
		if c, err = a.alertConfig(r.Context()); err == nil {
			err = a.send(r.Context(), c, "Test alert from NetRation.")
		}
	} else if err == nil {
		err = a.saveAlerts(r)
	}
	if err != nil {
		a.record(who(r).name, "failed: "+what+": "+err.Error(), remoteIP(r))
		reject(w, err, http.StatusBadRequest)
		return
	}
	a.record(who(r).name, what, remoteIP(r))
	http.Redirect(w, r, to, http.StatusSeeOther)
}
