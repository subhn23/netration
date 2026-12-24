// Package sites turns DNS names into domains and says what kind of site each is.
package sites

import (
	"fmt"
	"slices"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Other is the category of a domain nobody has classified.
const Other = "Other"

// builtin covers well-known domains only. Administrators add the rest.
var builtin = map[string]string{
	"Social media":                "facebook.com fbcdn.net instagram.com cdninstagram.com twitter.com x.com twimg.com linkedin.com licdn.com snapchat.com sc-cdn.net reddit.com redd.it pinterest.com tumblr.com quora.com sharechat.com threads.net",
	"Video and streaming":         "youtube.com googlevideo.com ytimg.com youtu.be netflix.com nflxvideo.net primevideo.com aiv-cdn.net hotstar.com jiocinema.com sonyliv.com zee5.com twitch.tv ttvnw.net vimeo.com dailymotion.com mxplayer.in tiktok.com tiktokcdn.com",
	"Music":                       "spotify.com scdn.co gaana.com jiosaavn.com saavn.com wynk.in soundcloud.com",
	"Messaging and calls":         "whatsapp.com whatsapp.net telegram.org t.me signal.org discord.com discordapp.com discord.gg zoom.us skype.com",
	"Work and office":             "microsoft.com office.com office.net office365.com microsoftonline.com sharepoint.com live.com outlook.com slack.com atlassian.com atlassian.net notion.so dropbox.com trello.com asana.com zoho.com zoho.in salesforce.com",
	"Search and email":            "google.com google.co.in gmail.com bing.com yahoo.com duckduckgo.com proton.me protonmail.com rediff.com",
	"AI tools":                    "openai.com chatgpt.com anthropic.com claude.ai perplexity.ai gemini.google huggingface.co",
	"Software development":        "github.com githubusercontent.com gitlab.com stackoverflow.com stackexchange.com npmjs.org npmjs.com pypi.org golang.org go.dev docker.com docker.io",
	"Education":                   "wikipedia.org wikimedia.org coursera.org udemy.com edx.org khanacademy.org byjus.com unacademy.com",
	"Shopping":                    "amazon.com amazon.in flipkart.com myntra.com meesho.com ajio.com ebay.com aliexpress.com snapdeal.com nykaa.com",
	"Banking and payments":        "paytm.com phonepe.com razorpay.com paypal.com onlinesbi.sbi sbi.co.in hdfcbank.com icicibank.com axisbank.com npci.org.in",
	"News and sport":              "bbc.com bbc.co.uk cnn.com nytimes.com indiatimes.com ndtv.com thehindu.com hindustantimes.com indianexpress.com cricbuzz.com espncricinfo.com espn.com",
	"Games":                       "steampowered.com steamcommunity.com steamcontent.com epicgames.com roblox.com rbxcdn.com riotgames.com pubgmobile.com supercell.com ea.com playstation.com xboxlive.com minecraft.net",
	"Gambling":                    "bet365.com betway.com 1xbet.com dream11.com stake.com",
	"Adult":                       "pornhub.com xvideos.com xnxx.com xhamster.com redtube.com youporn.com onlyfans.com",
	"Ads and tracking":            "doubleclick.net googlesyndication.com googleadservices.com google-analytics.com googletagmanager.com adnxs.com scorecardresearch.com appsflyer.com adjust.com criteo.com taboola.com outbrain.com",
	"Device and network services": "gstatic.com googleapis.com googleusercontent.com gvt1.com gvt2.com apple.com icloud.com mzstatic.com apple-dns.net windows.com windowsupdate.com msftconnecttest.com msftncsi.com akamai.net akamaiedge.net akamaized.net cloudflare.com cloudfront.net amazonaws.com azureedge.net fastly.net ntp.org ubuntu.com debian.org android.com mozilla.org mozilla.com",
}

var known = func() map[string]string {
	out := map[string]string{}
	for category, domains := range builtin {
		for _, d := range strings.Fields(domains) {
			out[d] = category
		}
	}
	return out
}()

// Domain is the site a looked-up name belongs to, such as bbc.co.uk for
// www.bbc.co.uk. It reports false for names that are not public websites.
func Domain(name string) (string, bool) {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, local := range []string{".arpa", ".local", ".lan", ".home", ".internal"} {
		if strings.HasSuffix(name, local) {
			return "", false
		}
	}
	if len(name) > 253 || strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '_')
	}) {
		return "", false
	}
	d, err := publicsuffix.EffectiveTLDPlusOne(name)
	if err != nil {
		return "", false
	}
	// A made-up ending, such as a printer's, is not a website.
	if suffix, listed := publicsuffix.PublicSuffix(d); !listed && !strings.Contains(suffix, ".") {
		return "", false
	}
	return d, true
}

// Category says what kind of site a domain is. The custom rules come first.
func Category(domain string, custom map[string]string) string {
	if c, ok := custom[domain]; ok {
		return c
	}
	if c, ok := known[domain]; ok {
		return c
	}
	suffix, _ := publicsuffix.PublicSuffix(domain)
	switch suffix {
	case "edu", "edu.in", "ac.in", "ac.uk", "res.in":
		return "Education"
	case "gov", "gov.in", "nic.in", "gov.uk":
		return "Government"
	}
	return Other
}

// Categories lists the built-in category names.
func Categories() []string {
	out := []string{"Government", Other}
	for c := range builtin {
		out = append(out, c)
	}
	slices.Sort(out)
	return out
}

// RulesSetting holds the administrator's own categories.
const RulesSetting = "site_categories"

// Blockable lists the kinds of website that have domains to block.
func Blockable(custom map[string]string) []string {
	var out []string
	for c := range builtin {
		out = append(out, c)
	}
	for _, c := range custom {
		if c != Other && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	slices.Sort(out)
	return out
}

// DomainsIn lists the known domains of these kinds. The custom rules come first.
func DomainsIn(categories []string, custom map[string]string) []string {
	var out []string
	for domain, c := range known {
		if _, moved := custom[domain]; !moved && slices.Contains(categories, c) {
			out = append(out, domain)
		}
	}
	for domain, c := range custom {
		if slices.Contains(categories, c) {
			out = append(out, domain)
		}
	}
	slices.Sort(out)
	return out
}

const maxRules = 5000

// ParseRules reads custom categories, one "domain category name" per line.
func ParseRules(text string) (map[string]string, error) {
	out := map[string]string{}
	for n, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		domain, ok := Domain(fields[0])
		category := strings.Join(fields[1:], " ")
		if !ok || category == "" || len(category) > 40 {
			return nil, fmt.Errorf("line %d: write a domain and then its category, such as example.com Games", n+1)
		}
		if out[domain] = category; len(out) > maxRules {
			return nil, fmt.Errorf("at most %d rules", maxRules)
		}
	}
	return out, nil
}
