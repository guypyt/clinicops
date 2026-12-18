package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const testOrigin = "https://clinic.example"
const validBody = `{"email":"Staff@example.invalid","password":" synthetic "}`

type fakeLogin struct {
	calls                  int
	ctx                    context.Context
	email, password, token string
	result                 LoginResult
	err                    error
	cancel                 context.CancelFunc
}

func newFakeLogin() *fakeLogin {
	return &fakeLogin{result: LoginResult{
		Principal: Principal{StaffID: 42, Role: "staff"},
		Token:     tokenVector,
		ExpiresAt: time.Date(2032, 3, 4, 5, 6, 7, 890123000, time.FixedZone("fixture", 7*3600)),
	}}
}

func (f *fakeLogin) Login(ctx context.Context, email, password string) (LoginResult, error) {
	f.calls++
	f.ctx, f.email, f.password = ctx, email, password
	if f.cancel != nil {
		f.cancel()
	}
	return f.result, f.err
}
func (f *fakeLogin) Logout(ctx context.Context, token string) error {
	f.calls++
	f.ctx, f.token = ctx, token
	if f.cancel != nil {
		f.cancel()
	}
	return f.err
}

func testHandler(t *testing.T) (*Handler, *fakeLogin) {
	t.Helper()
	f := newFakeLogin()
	h, err := NewHandler(f, ProductionHTTPS, testOrigin, NewIPLimiter())
	if err != nil {
		t.Fatal("could not build handler")
	}
	return h, f
}

func authRequest(path, body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/auth/"+path, strings.NewReader(body))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	return r
}

func serveAuth(h *Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	if r.URL.Path == "/auth/login" {
		h.Login(w, r)
	} else {
		h.Logout(w, r)
	}
	return w
}

func checkFailure(t *testing.T, w *httptest.ResponseRecorder, status int, message string) {
	t.Helper()
	header := w.Result().Header
	if w.Code != status || w.Body.String() != `{"error":"`+message+`"}` ||
		header.Get("Cache-Control") != "no-store" || header.Get("Content-Type") != "application/json" ||
		len(header.Values("Set-Cookie")) != 0 || header.Get("WWW-Authenticate") != "" ||
		header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("unexpected failure response, status %d, want %d", w.Code, status)
	}
}

func TestHandlerMe(t *testing.T) {
	h, f := testHandler(t)
	r := httptest.NewRequest("GET", "/auth/me", nil)
	w := httptest.NewRecorder()
	h.Me(w, r)
	checkFailure(t, w, 500, "internal server error")
	w = httptest.NewRecorder()
	h.Me(w, r.WithContext(withPrincipal(r.Context(), Principal{42, "admin"})))
	header := w.Result().Header
	if f.calls != 0 || w.Code != 200 || w.Body.String() != `{"id":42,"role":"admin"}` ||
		header.Get("Content-Type") != "application/json" || header.Get("Cache-Control") != "no-store" || len(header.Values("Set-Cookie")) != 0 {
		t.Fatal("unexpected identity response")
	}
}

func TestHandlerLogin(t *testing.T) {
	h, f := testHandler(t)
	type key struct{}
	r := authRequest("login", `{"email":" Test@EXAMPLE.invalid ","password":" \tก\u0065\u0301\ud83d\ude00\u0000 "}`)
	ctx := context.WithValue(t.Context(), key{}, 1)
	w := serveAuth(h, r.WithContext(ctx))
	header := w.Result().Header
	if f.calls != 1 || f.ctx != ctx || f.email != " Test@EXAMPLE.invalid " || f.password != " \tกe\u0301😀\x00 " {
		t.Fatal("request context or credential bytes changed")
	}
	if w.Code != 200 || w.Body.String() != `{"id":42,"role":"staff"}` ||
		header.Get("Cache-Control") != "no-store" || header.Get("Content-Type") != "application/json" ||
		len(header.Values("Set-Cookie")) != 1 || header.Get("Authorization") != "" {
		t.Fatal("unexpected login response")
	}
}

func TestHandlerInvalidResult(t *testing.T) {
	for _, change := range []func(*LoginResult){
		func(r *LoginResult) { r.Token = "" },
		func(r *LoginResult) { r.Token = tokenVector[:42] + "9" },
		func(r *LoginResult) { r.Principal.StaffID = 0 },
		func(r *LoginResult) { r.Principal.Role = "unexpected" },
		func(r *LoginResult) { r.ExpiresAt = time.Time{} },
		func(r *LoginResult) { r.ExpiresAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) },
	} {
		h, f := testHandler(t)
		change(&f.result)
		checkFailure(t, serveAuth(h, authRequest("login", validBody)), 500, "internal server error")
	}
}

func TestHandlerServiceFailures(t *testing.T) {
	for _, tc := range []struct {
		cause   error
		status  int
		message string
	}{
		{ErrInvalidCredentials, 401, "invalid credentials"}, {ErrInvalidSession, 401, "invalid session"},
		{ErrLoginRateLimited, 429, "too many requests"}, {ErrHashCapacityExceeded, 503, "service unavailable"},
		{ErrAuthUnavailable, 503, "service unavailable"}, {context.DeadlineExceeded, 503, "service unavailable"},
		{context.Canceled, 503, "service unavailable"}, {ErrAuthPersistence, 500, "internal server error"},
		{ErrSessionTokenCollision, 500, "internal server error"}, {errors.New("private failure"), 500, "internal server error"},
	} {
		for _, path := range []string{"login", "logout"} {
			h, f := testHandler(t)
			f.err = fmt.Errorf("private detail: %w", tc.cause)
			r := authRequest(path, validBody)
			r.Header.Set("Cookie", productionName+"="+tokenVector)
			checkFailure(t, serveAuth(h, r), tc.status, tc.message)
			if f.calls != 1 || f.ctx != r.Context() || (path == "logout" && f.token != tokenVector) {
				t.Fatal("wrong service invocation")
			}
		}
	}
}

func TestHandlerMethodAndLogout(t *testing.T) {
	h, f := testHandler(t)
	for _, path := range []string{"login", "logout"} {
		r := authRequest(path, "")
		r.Method = "GET"
		r.Header.Del("Origin")
		w := serveAuth(h, r)
		checkFailure(t, w, 405, "method not allowed")
		if w.Result().Header.Get("Allow") != "POST" {
			t.Fatal("missing Allow")
		}
	}
	r := authRequest("logout", `{"token":"`+tokenVector+`"}`)
	r.Header.Del("Content-Type")
	r.Header.Set("Authorization", "Bearer "+tokenVector)
	r.URL.RawQuery = "token=" + tokenVector
	r.RemoteAddr = "not-a-peer"
	w := serveAuth(h, r)
	if w.Code != 204 || w.Body.Len() != 0 || f.calls != 0 || len(h.limiter.peers) != 0 || len(w.Result().Cookies()) != 1 {
		t.Fatal("method or missing-cookie handling failed")
	}
}

func TestStrictLoginJSON(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"empty", ""}, {"broken", "{"}, {"unknown", `{"email":"a","password":"p","extra":1}`},
		{"duplicate email", `{"email":"a","email":"b","password":"p"}`},
		{"duplicate password", `{"email":"a","password":"p","password":"p"}`},
		{"escaped duplicate", `{"email":"a","\u0065mail":"b","password":"p"}`},
		{"wrong case", `{"Email":"a","password":"p"}`}, {"wrong password case", `{"email":"a","Password":"p"}`},
		{"no email", `{"password":"p"}`}, {"no password", `{"email":"a"}`},
		{"null password", `{"email":"a","password":null}`}, {"null email", `{"email":null,"password":"p"}`},
		{"number", `{"email":1,"password":"p"}`}, {"bool", `{"email":"a","password":true}`},
		{"nested", `{"email":"a","password":{}}`}, {"null", "null"}, {"array", "[]"}, {"string", `"x"`}, {"primitive", "1"},
		{"trailing", validBody + "{}"}, {"garbage", validBody + "x"},
		{"invalid utf8", `{"email":"a","password":"` + "\xff" + `"}`},
		{"high surrogate", `{"email":"\ud800","password":"p"}`},
		{"low surrogate", `{"email":"a","password":"\udc00"}`},
		{"broken pair", `{"email":"a","password":"\ud800\u0041"}`},
		{"bad escape", `{"email":"\uXYZ1","password":"p"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, f := testHandler(t)
			checkFailure(t, serveAuth(h, authRequest("login", tc.body)), 400, "invalid request")
			if f.calls != 0 {
				t.Fatal("invalid request reached service")
			}
		})
	}
}

func TestStrictLoginMedia(t *testing.T) {
	for _, values := range [][]string{
		nil, {""},
		{"text/plain"},
		{"application/json,"},
		{"application/json; charset"},
		{"application/json;"},
		{"application/json\u00a0"},
		{"application/json;\u00a0charset=utf-8"},
		{"application/json; charset =utf-8"},
		{"application/json; charset=\tutf-8"},
		{"application/json; char\u017fet=utf-8"},
		{"application/json; charset=latin1"},
		{"application/json; q=1"},
		{"application/json; charset=utf-8; charset=utf-8"},
		{"application/json; charset*=utf-8''UTF-8"},
		{"application/json", "application/json"},
		{"application/json, application/json"},
	} {
		h, f := testHandler(t)
		r := authRequest("login", validBody)
		r.Header["Content-Type"] = values
		checkFailure(t, serveAuth(h, r), 415, "unsupported media type")
		if f.calls != 0 {
			t.Fatal("invalid media type reached service")
		}
	}
	h, f := testHandler(t)
	r := authRequest("login", validBody)
	r.Header.Set("Content-Encoding", "gzip")
	checkFailure(t, serveAuth(h, r), 415, "unsupported media type")
	if f.calls != 0 {
		t.Fatal("encoded body reached service")
	}
	for _, media := range []string{"application/json", "Application/JSON \t;\tcharset=UTF-8", `application/json; Charset="utf-8"`} {
		r := authRequest("login", `{"password":"","\u0065mail":""}`)
		r.Header.Set("Content-Type", media)
		if serveAuth(h, r).Code != 200 || f.email != "" || f.password != "" {
			t.Fatal("transport rejected a valid object")
		}
	}
	if f.calls != 3 {
		t.Fatal("expected service validation of empty strings")
	}
}

func TestStrictLoginBodyLimit(t *testing.T) {
	exact := validBody + strings.Repeat(" ", 8192-len(validBody))
	h, f := testHandler(t)
	if serveAuth(h, authRequest("login", exact)).Code != 200 {
		t.Fatal("8192 byte request rejected")
	}
	for _, length := range []int64{8193, -1, 1} {
		r := authRequest("login", exact+"!")
		r.ContentLength = length
		checkFailure(t, serveAuth(h, r), 413, strings.ToLower(http.StatusText(413)))
	}
	if f.calls != 1 {
		t.Fatal("oversized request reached service")
	}
}

type cancelReader struct {
	cancel context.CancelFunc
	io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	r.cancel()
	return r.Reader.Read(p)
}

func TestHandlerInterruptedBody(t *testing.T) {
	h, f := testHandler(t)
	r := authRequest("login", validBody)
	r.Body = io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
	checkFailure(t, serveAuth(h, r), 400, "invalid request")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r = authRequest("login", validBody).WithContext(ctx)
	r.Body = io.NopCloser(cancelReader{cancel, r.Body})
	w := &failedWriter{ResponseWriter: httptest.NewRecorder()}
	h.Login(w, r)
	if f.calls != 0 || w.statuses != 0 || w.writes != 0 || w.Header().Get("Set-Cookie") != "" {
		t.Fatal("interrupted request reached service or wrote after cancellation")
	}
}

type failedWriter struct {
	http.ResponseWriter
	statuses, writes int
}

func (w *failedWriter) WriteHeader(status int)    { w.statuses++; w.ResponseWriter.WriteHeader(status) }
func (w *failedWriter) Write([]byte) (int, error) { w.writes++; return 0, io.ErrClosedPipe }

func TestHandlerWriteFailure(t *testing.T) {
	h, f := testHandler(t)
	w := &failedWriter{ResponseWriter: httptest.NewRecorder()}
	h.Login(w, authRequest("login", validBody))
	if w.statuses != 1 || w.writes != 1 || f.calls != 1 {
		t.Fatal("response or service was retried")
	}
}

func TestHandlerCancellation(t *testing.T) {
	for _, path := range []string{"login", "logout"} {
		for _, before := range []bool{true, false} {
			h, f := testHandler(t)
			ctx, cancel := context.WithCancel(t.Context())
			want := 1
			if before {
				cancel()
				want = 0
			} else {
				f.cancel = cancel
			}
			r := authRequest(path, validBody).WithContext(ctx)
			r.Header.Set("Cookie", productionName+"="+tokenVector)
			w := &failedWriter{ResponseWriter: httptest.NewRecorder()}
			if path == "login" {
				h.Login(w, r)
			} else {
				h.Logout(w, r)
			}
			cancel()
			if f.calls != want || w.writes != 0 || w.statuses != 0 || w.Header().Get("Set-Cookie") != "" {
				t.Fatal("canceled request continued")
			}
		}
		h, f := testHandler(t)
		ctx, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
		checkFailure(t, serveAuth(h, authRequest(path, validBody).WithContext(ctx)), 503, "service unavailable")
		cancel()
		if f.calls != 0 {
			t.Fatal("expired request reached service")
		}
	}
}
