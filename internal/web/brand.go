package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"netration/internal/store"
)

// Brand is how an organisation makes the screens its own.
type Brand struct {
	Name    string // shown instead of the product name
	Accent  string // #RRGGBB
	Welcome string // above the user sign-in form
	Notice  string // below it, such as the terms of use
	Support string // who to contact for help
	Logo    []byte // PNG or JPEG
	Version int    // changes with every save, so browsers fetch the new one
}

const (
	brandSetting = "brand"
	defaultName  = "NetRation"
	maxLogo      = 200_000
)

var accentColour = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func defaultBrand() Brand {
	return Brand{Name: defaultName, Accent: "#0F62FE", Notice: "Data use and sites visited may be logged."}
}

func loadBrand(ctx context.Context, st *store.Store) Brand {
	b := defaultBrand()
	saved, err := st.Setting(ctx, brandSetting)
	if err != nil || json.Unmarshal([]byte(saved), &b) != nil {
		return defaultBrand()
	}
	return b
}

// LogoURL is the logo's address, or empty without a logo.
func (b Brand) LogoURL() string {
	if len(b.Logo) == 0 {
		return ""
	}
	return fmt.Sprintf("/brand/logo?v=%d", b.Version)
}

type rgb [3]float64

func parseRGB(s string) rgb {
	var out rgb
	for i := range out {
		v, _ := strconv.ParseUint(s[1+2*i:3+2*i], 16, 8)
		out[i] = float64(v)
	}
	return out
}

func (c rgb) hex() string {
	return fmt.Sprintf("#%02X%02X%02X", int(c[0]+0.5), int(c[1]+0.5), int(c[2]+0.5))
}

func luminance(c rgb) float64 {
	var l [3]float64
	for i, v := range c {
		if v /= 255; v <= 0.04045 {
			l[i] = v / 12.92
		} else {
			l[i] = math.Pow((v+0.055)/1.055, 2.4)
		}
	}
	return 0.2126*l[0] + 0.7152*l[1] + 0.0722*l[2]
}

func contrast(a, b rgb) float64 {
	x, y := luminance(a), luminance(b)
	return (max(x, y) + 0.05) / (min(x, y) + 0.05)
}

// readable shades c towards black or white until it can be read on surface.
func readable(c, surface, towards rgb) rgb {
	out := c
	for t := 0.05; contrast(out, surface) < 4.5 && t <= 1; t += 0.05 {
		for i := range out {
			out[i] = c[i] + (towards[i]-c[i])*t
		}
	}
	return out
}

// css overrides Sutra's accent with the brand colour, keeping text legible in
// both themes whatever colour was chosen.
func (b Brand) css() string {
	accent := rgb{15, 98, 254}
	if accentColour.MatchString(b.Accent) {
		accent = parseRGB(b.Accent)
	}
	white, black := rgb{255, 255, 255}, rgb{22, 22, 22}
	on := white
	if contrast(accent, black) > contrast(accent, white) {
		on = black
	}
	light := readable(accent, rgb{244, 244, 244}, rgb{0, 0, 0})
	dark := readable(accent, rgb{57, 57, 57}, white)
	vars := func(text, focus rgb) string {
		return fmt.Sprintf("--su-accent:%s;--su-on-accent:%s;--su-accent-text:%s;--su-focus:%s;",
			accent.hex(), on.hex(), text.hex(), focus.hex())
	}
	return ":root,[data-theme=light]{" + vars(light, light) + "}\n" +
		"@media (prefers-color-scheme:dark){:root:not([data-theme=light]){" + vars(dark, white) + "}}\n" +
		"[data-theme=dark]{" + vars(dark, white) + "}\n"
}

// brandRoutes serves what both the portal and the admin screen need to look
// right, without signing in.
func brandRoutes(mux *http.ServeMux, st *store.Store) {
	mux.Handle("GET /static/", http.FileServerFS(static))
	mux.HandleFunc("GET /brand.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		io.WriteString(w, loadBrand(r.Context(), st).css())
	})
	mux.HandleFunc("GET /brand/logo", func(w http.ResponseWriter, r *http.Request) {
		b := loadBrand(r.Context(), st)
		if len(b.Logo) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", http.DetectContentType(b.Logo))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Write(b.Logo)
	})
}

var presets = []struct{ Colour, Name string }{
	{"#0F62FE", "Blue"}, {"#007D79", "Teal"}, {"#198038", "Green"}, {"#8A3FFC", "Purple"},
	{"#D02670", "Magenta"}, {"#DA1E28", "Red"}, {"#BA4E00", "Orange"}, {"#393939", "Graphite"},
}

func (a *Admin) brandPage(w http.ResponseWriter, r *http.Request) {
	a.page(w, r, "branding.html", "Branding", map[string]any{"Presets": presets})
}

func text(r *http.Request, field string, limit int) (string, error) {
	v := strings.TrimSpace(r.PostFormValue(field))
	if utf8.RuneCountInString(v) > limit {
		return "", fmt.Errorf("%s: at most %d characters", field, limit)
	}
	return v, nil
}

func (a *Admin) setBrand(r *http.Request) error {
	if err := r.ParseMultipartForm(maxLogo * 2); err != nil {
		return errors.New("the upload is too large: the logo can be at most 200 kB")
	}
	ctx := r.Context()
	b := loadBrand(ctx, a.Sessions.Store)
	var errs [4]error
	b.Name, errs[0] = text(r, "name", 40)
	b.Welcome, errs[1] = text(r, "welcome", 200)
	b.Notice, errs[2] = text(r, "notice", 500)
	b.Support, errs[3] = text(r, "support", 100)
	if err := errors.Join(errs[:]...); err != nil {
		return err
	}
	if b.Name == "" {
		b.Name = defaultName
	}
	// A typed colour wins over a swatch.
	colour := strings.TrimSpace(r.PostFormValue("custom"))
	if colour == "" {
		colour = r.PostFormValue("accent")
	}
	if !accentColour.MatchString(colour) {
		return errors.New("enter the colour as #RRGGBB")
	}
	b.Accent = strings.ToUpper(colour)

	if r.PostFormValue("remove_logo") != "" {
		b.Logo = nil
	}
	if file, header, err := r.FormFile("logo"); err == nil {
		defer file.Close()
		if header.Size > 0 {
			data, err := io.ReadAll(io.LimitReader(file, maxLogo+1))
			if err != nil {
				return err
			}
			// SVG is refused because it can carry scripts.
			if kind := http.DetectContentType(data); len(data) > maxLogo || (kind != "image/png" && kind != "image/jpeg") {
				return errors.New("the logo must be a PNG or JPEG of at most 200 kB")
			}
			b.Logo = data
		}
	}
	b.Version++
	data, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return a.Sessions.Store.SetSetting(ctx, brandSetting, string(data))
}
