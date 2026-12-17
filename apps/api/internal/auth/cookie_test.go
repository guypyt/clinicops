package auth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const productionName = "__Host-clinicops_session"
const developmentName = "clinicops_session"

func TestCookieProfiles(t *testing.T) {
	for _, tc := range []struct {
		profile      CookiePolicy
		origin, name string
		secure       bool
	}{
		{ProductionHTTPS, testOrigin, productionName, true}, {DevelopmentHTTP, "http://localhost:3000", developmentName, false},
	} {
		f := newFakeLogin()
		h, err := NewHandler(f, tc.profile, tc.origin, NewIPLimiter())
		if err != nil {
			t.Fatal("constructor failed")
		}
		for _, path := range []string{"login", "logout"} {
			r := authRequest(path, validBody)
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-Forwarded-Proto", "http")
			r.Host = "spoof.invalid"
			w := serveAuth(h, r)
			resp := w.Result()
			cookies := resp.Cookies()
			if len(resp.Header.Values("Set-Cookie")) != 1 || len(cookies) != 1 {
				t.Fatal("expected one cookie")
			}
			c := cookies[0]
			wire := resp.Header.Get("Set-Cookie")
			if c.Name != tc.name || c.Secure != tc.secure ||
				!c.HttpOnly || c.Path != "/" ||
				c.Domain != "" || strings.Contains(strings.ToLower(wire), "domain=") ||
				c.SameSite != http.SameSiteLaxMode {
				t.Fatal("incorrect cookie scope or flags")
			}
			if path == "login" {
				if w.Code != 200 || c.Value != tokenVector ||
					!c.Expires.Equal(f.result.ExpiresAt.Truncate(time.Second)) || c.MaxAge != 0 ||
					strings.Contains(wire, "Max-Age") {
					t.Fatal("invalid issued cookie")
				}
			} else if w.Code != 204 || w.Body.Len() != 0 ||
				c.Value != "" || c.MaxAge != -1 ||
				!strings.Contains(wire, "Max-Age=0") || !c.Expires.Equal(time.Unix(1, 0)) {
				t.Fatal("invalid deletion cookie")
			}
		}
	}
}

func TestCookieExtraction(t *testing.T) {
	const pair = productionName + "=" + tokenVector
	const malformed = productionName + "=bad\\value"
	for _, tc := range []struct {
		name             string
		headers          []string
		want             string
		found, duplicate bool
	}{
		{"absent", nil, "", false, false},
		{"unrelated", []string{"a=b; other=x; " + developmentName + "=" + tokenVector}, "", false, false},
		{"valid", []string{"other=1; " + pair + "; x=y"}, tokenVector, true, false},
		{"bad", []string{malformed}, "bad\\value", true, false},
		{"empty", []string{productionName + "="}, "", true, false},
		{"unmodified", []string{productionName + "= " + tokenVector + " "}, " " + tokenVector + " ", true, false},
		{"same header", []string{pair + "; " + pair}, "", false, true},
		{"joined headers", []string{pair + ", " + malformed}, "", false, true},
		{"invalid comma", []string{pair + ",other=1"}, tokenVector + ",other=1", true, false},
		{"two headers", []string{pair, pair}, "", false, true},
		{"hidden", []string{pair + "; " + malformed}, "", false, true},
		{"malformed first", []string{malformed, pair}, "", false, true},
		{"missing equals", []string{pair + "; " + productionName}, "", false, true},
		{"bad quotes", []string{productionName + "=\"bad; " + pair}, "", false, true},
		{"name whitespace", []string{pair + "; " + productionName + " =bad"}, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := testHandler(t)
			r := authRequest("logout", "unused")
			r.Header["Cookie"] = tc.headers
			if tc.name == "hidden" && len(r.CookiesNamed(productionName)) != 1 {
				t.Fatal("expected standard parser to skip malformed value")
			}
			value, found, duplicate := ProductionHTTPS.sessionCookie(r)
			if value != tc.want || found != tc.found || duplicate != tc.duplicate {
				t.Fatal("incorrect cookie extraction")
			}
			w := serveAuth(h, r)
			if duplicate {
				checkFailure(t, w, 400, "invalid request")
				if f.calls != 0 {
					t.Fatal("duplicate reached service")
				}
				return
			}
			if w.Code != 204 || w.Body.Len() != 0 ||
				w.Result().Header.Get("Cache-Control") != "no-store" || len(w.Result().Cookies()) != 1 ||
				f.token != tc.want || (found && f.calls != 1) ||
				(!found && f.calls != 0) {
				t.Fatal("unexpected logout result")
			}
		})
	}
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("Cookie", pair)
	if _, found, _ := DevelopmentHTTP.sessionCookie(r); found {
		t.Fatal("accepted production cookie in development")
	}
}
