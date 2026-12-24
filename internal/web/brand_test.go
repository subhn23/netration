package web

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"netration/internal/session"
	"netration/internal/store"
)

func TestAccentStaysReadable(t *testing.T) {
	for _, colour := range []string{"#FFFF00", "#FFFFFF", "#000000", "#0F62FE", "#7F7F7F"} {
		c := parseRGB(colour)
		if got := contrast(readable(c, rgb{244, 244, 244}, rgb{}), rgb{244, 244, 244}); got < 4.5 {
			t.Errorf("%s on light: %.2f", colour, got)
		}
		if got := contrast(readable(c, rgb{57, 57, 57}, rgb{255, 255, 255}), rgb{57, 57, 57}); got < 4.5 {
			t.Errorf("%s on dark: %.2f", colour, got)
		}
	}
	if css := (Brand{Accent: "red}body{display:none"}).css(); strings.Contains(css, "display") {
		t.Errorf("unchecked colour in CSS: %s", css)
	}
}

func TestBranding(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := &session.Manager{Store: st, FW: nopFW{}}
	admin, signedIn := newAdmin(t, &Admin{Sessions: m})
	portal := (&Portal{Sessions: m, URL: "https://portal.test",
		MACFor: func(string) (string, error) { return "aa:bb:cc:dd:ee:ff", nil }}).Handler()

	save := func(logo []byte, fields map[string]string) int {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for k, v := range fields {
			form.WriteField(k, v)
		}
		if logo != nil {
			part, _ := form.CreateFormFile("logo", "logo.png")
			part.Write(logo)
		}
		form.Close()
		r := httptest.NewRequest("POST", "/admin/branding", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("Cookie", signedIn["Cookie"])
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, r)
		return w.Code
	}
	good := map[string]string{"name": `Acme <Net>`, "accent": "#007D79", "welcome": "Hello there", "notice": "Be kind"}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 5000)...) // larger than the other forms allow
	if code := save(png, good); code != http.StatusSeeOther {
		t.Fatalf("save: %d", code)
	}
	if code := save([]byte(`<svg onload="x()"/>`), good); code != http.StatusBadRequest {
		t.Errorf("accepted an SVG: %d", code)
	}
	if code := save(nil, map[string]string{"name": "x", "accent": "teal"}); code != http.StatusBadRequest {
		t.Errorf("accepted a bad colour: %d", code)
	}
	if b := loadBrand(context.Background(), st); b.Accent != "#007D79" || len(b.Logo) != len(png) {
		t.Fatalf("saved %q, logo %d bytes", b.Accent, len(b.Logo))
	}

	page := request(portal, "GET", "/", nil, nil).Body.String()
	for _, want := range []string{"Acme &lt;Net&gt;", "Hello there", "Be kind", "/brand/logo?v=1"} {
		if !strings.Contains(page, want) {
			t.Errorf("portal is missing %q", want)
		}
	}
	if strings.Contains(page, "NetRation") {
		t.Error("the product name still shows on the portal")
	}
	for path, want := range map[string]string{"/brand.css": "--su-accent:#007D79", "/brand/logo": "PNG", "/static/app.css": "shell"} {
		if w := request(portal, "GET", path, nil, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	if body := request(admin, "GET", "/admin/users", nil, signedIn).Body.String(); strings.Contains(body, "NetRation") {
		t.Error("the product name still shows on the admin screen")
	}
}
