package auth

import (
	"net/http"
	"strings"
	"time"
)

// CookiePolicy selects a fixed host-only cookie profile at startup.
type CookiePolicy uint8

const (
	ProductionHTTPS CookiePolicy = iota + 1
	DevelopmentHTTP
)

func (p CookiePolicy) cookie() http.Cookie {
	c := http.Cookie{Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode}
	switch p {
	case ProductionHTTPS:
		c.Name = "__Host-clinicops_session"
		c.Secure = true
	case DevelopmentHTTP:
		c.Name = "clinicops_session"
	}
	return c
}

func (p CookiePolicy) issue(w http.ResponseWriter, result LoginResult) {
	c := p.cookie()
	c.Value = result.Token
	c.Expires = result.ExpiresAt.UTC()
	http.SetCookie(w, &c)
}

func (p CookiePolicy) clear(w http.ResponseWriter) {
	c := p.cookie()
	c.MaxAge = -1
	c.Expires = time.Unix(1, 0).UTC()
	http.SetCookie(w, &c)
}

// Count names before validating values. Request.Cookies can silently drop
// malformed values, hiding duplicates. Preserve the credential bytes as sent.
func (p CookiePolicy) sessionCookie(r *http.Request) (token string, found, duplicate bool) {
	name := p.cookie().Name
	for _, line := range r.Header.Values("Cookie") {
		for part := range strings.SplitSeq(line, ";") {
			// A comma is illegal here. Count names in incorrectly joined
			// headers for ambiguity, but never truncate a credential at a comma.
			for item := range strings.SplitSeq(part, ",") {
				key, _, _ := strings.Cut(item, "=")
				if strings.Trim(key, " \t") != name {
					continue
				}
				if found {
					return "", false, true
				}
				found = true
				if namePart, value, _ := strings.Cut(part, "="); strings.Trim(namePart, " \t") == name {
					token = value
				}
			}
		}
	}
	return token, found, false
}
