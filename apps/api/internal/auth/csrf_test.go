package auth

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOriginConfiguration(t *testing.T) {
	for _, origin := range []string{"https://clinic.example", "https://localhost:8443", "https://127.0.0.1", "https://[2001:db8::1]:8000"} {
		if _, err := NewHandler(&fakeLogin{}, ProductionHTTPS, origin, NewIPLimiter()); err != nil {
			t.Error("valid HTTPS origin rejected")
		}
	}
	for _, origin := range []string{
		"",
		"null",
		"https://",
		"ftp://clinic.example",
		"http://clinic.example",
		"https://clinic.example/",
		"https://clinic.example/auth",
		"https://user:pw@clinic.example",
		"https://clinic.example?",
		"https://clinic.example?a",
		"https://clinic.example#",
		"https://clinic.example#s",
		"https://*.example",
		"https://a.example https://b.example",
		"https://a.example,https://b.example",
		"HTTPS://clinic.example",
		"https://Clinic.example",
		"https://clinic.example:",
		"https://clinic.example:443",
		"https://clinic.example:080",
		"https://clinic.example:65536",
		"https://clinic.example:0",
		"https://[fe80::1%25en0]",
		"https://bad..example",
		"https://-bad.example",
		"https://127.1",
		"https://0x7f000001",
		"https://[127.0.0.1]",
		"https://clinic.example\n",
		"https://" + strings.Repeat("a.", 127) + "test",
	} {
		if h, err := NewHandler(&fakeLogin{}, ProductionHTTPS, origin, NewIPLimiter()); err == nil || h != nil {
			t.Errorf("accepted invalid configuration %q", origin)
		}
	}
	for _, origin := range []string{"http://localhost:80", "http://localhost/", "https://localhost"} {
		if _, err := NewHandler(&fakeLogin{}, DevelopmentHTTP, origin, NewIPLimiter()); err == nil {
			t.Error("accepted invalid development configuration")
		}
	}
	var typedNil *Service
	for _, svc := range []LoginService{nil, typedNil} {
		if _, err := NewHandler(svc, ProductionHTTPS, testOrigin, NewIPLimiter()); err == nil {
			t.Error("missing service accepted")
		}
	}
	for _, limiter := range []*IPLimiter{nil, {}} {
		if _, err := NewHandler(&fakeLogin{}, ProductionHTTPS, testOrigin, limiter); err == nil {
			t.Error("missing limiter accepted")
		}
	}
	if _, err := NewHandler(&fakeLogin{}, 0, testOrigin, NewIPLimiter()); err == nil {
		t.Error("missing profile accepted")
	}
	if (TrustedOrigin{}).Accepts(httptest.NewRequest("POST", "/", nil)) {
		t.Fatal("zero origin accepted")
	}
}

func TestOriginBothHandlers(t *testing.T) {
	h, f := testHandler(t)
	for _, values := range [][]string{
		nil, {""},
		{"null"},
		{testOrigin, testOrigin},
		{testOrigin, "https://other.example"},
		{testOrigin + "," + testOrigin},
		{testOrigin + " " + testOrigin},
		{"http://clinic.example"},
		{"https://clinic.example:443"},
		{"https://clinic.example:8080"},
		{"https://other.example"},
		{"https://evilclinic.example"},
		{testOrigin + ".evil"},
		{"https://sub.clinic.example"},
		{testOrigin + "/"},
		{" " + testOrigin},
	} {
		for _, path := range []string{"login", "logout"} {
			r := authRequest(path, validBody)
			r.Host = "evil.example"
			r.Header["Origin"] = values
			r.Header.Set("Referer", testOrigin+"/")
			r.Header.Set("Sec-Fetch-Site", "same-origin")
			r.Header.Set("X-Forwarded-Host", "clinic.example")
			r.Header.Set("X-Forwarded-Proto", "https")
			r.Header.Set("Cookie", productionName+"="+tokenVector)
			w := serveAuth(h, r)
			checkFailure(t, w, 403, "forbidden")
		}
	}
	if f.calls != 0 || len(h.limiter.peers) != 0 {
		t.Fatal("origin rejection reached limiter or service")
	}
}
