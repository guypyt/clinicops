package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

type validateFunc func(context.Context, string) (Principal, error)

func (f validateFunc) ValidateSession(ctx context.Context, token string) (Principal, error) {
	return f(ctx, token)
}

func TestMiddlewareConfiguration(t *testing.T) {
	var service *Service
	for _, v := range []SessionValidator{nil, service, validateFunc(nil)} {
		if m, err := NewMiddleware(v, ProductionHTTPS); err == nil || m != nil {
			t.Fatal("nil validator accepted")
		}
	}
	if m, err := NewMiddleware(&Service{}, CookiePolicy(9)); err == nil || m != nil {
		t.Fatal("invalid cookie policy accepted")
	}
	m, err := NewMiddleware(&Service{}, ProductionHTTPS)
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []http.Handler{nil, http.HandlerFunc(nil), (*http.ServeMux)(nil)} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("nil handler not rejected during composition")
				}
			}()
			m.RequireAuth(next)
		}()
	}
}

func protectedRequest(ctx context.Context) *http.Request {
	r := httptest.NewRequestWithContext(ctx, "GET", "/auth/me", nil)
	r.Header.Set("Cookie", productionName+"="+tokenVector)
	return r
}

func TestMiddlewareSuccess(t *testing.T) {
	r := protectedRequest(t.Context())
	want := Principal{StaffID: 42, Role: "admin"}
	validations, downstream := 0, 0
	m, err := NewMiddleware(validateFunc(func(ctx context.Context, token string) (Principal, error) {
		validations++
		if ctx != r.Context() || token != tokenVector {
			t.Fatal("validator received wrong request")
		}
		return want, nil
	}), ProductionHTTPS)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	m.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downstream++
		if p, ok := PrincipalFromContext(r.Context()); !ok || p != want {
			t.Fatal("wrong identity")
		}
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(w, r)
	if validations != 1 || downstream != 1 {
		t.Fatal("expected one validation and one downstream call")
	}
}

func TestMiddlewareFailures(t *testing.T) {
	pair := productionName + "=" + tokenVector
	for _, tc := range []struct {
		name      string
		cookies   []string
		calls     int
		principal Principal
		err       error
		status    int
		message   string
	}{
		{"missing", nil, 0, Principal{}, nil, 401, "invalid session"},
		{"alternate", []string{developmentName + "=" + tokenVector}, 0, Principal{}, nil, 401, "invalid session"},
		{"duplicate", []string{pair + "; " + pair}, 0, Principal{}, nil, 401, "invalid session"},
		{"multiple headers", []string{pair, pair}, 0, Principal{}, nil, 401, "invalid session"},
		{"malformed duplicate", []string{pair, productionName + "=bad\\value"}, 0, Principal{}, nil, 401, "invalid session"},
		{"malformed", []string{productionName + "=bad"}, 1, Principal{}, ErrInvalidSession, 401, "invalid session"},
		{"invalid session", []string{pair}, 1, Principal{}, ErrInvalidSession, 401, "invalid session"},
		{"outage", []string{pair}, 1, Principal{}, ErrAuthUnavailable, 503, "service unavailable"},
		{"deadline", []string{pair}, 1, Principal{}, context.DeadlineExceeded, 503, "service unavailable"},
		{"persistence", []string{pair}, 1, Principal{}, ErrAuthPersistence, 500, "internal server error"},
		{"unexpected", []string{pair}, 1, Principal{}, errors.New("private detail"), 500, "internal server error"},
		{"wrong domain error", []string{pair}, 1, Principal{}, ErrInvalidCredentials, 500, "internal server error"},
		{"invalid id", []string{pair}, 1, Principal{Role: "staff"}, nil, 500, "internal server error"},
		{"invalid role", []string{pair}, 1, Principal{StaffID: 42, Role: "unexpected"}, nil, 500, "internal server error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			validator := validateFunc(func(ctx context.Context, token string) (Principal, error) {
				calls++
				if tc.err != nil {
					return Principal{}, fmt.Errorf("sensitive: %w", tc.err)
				}
				return tc.principal, nil
			})
			m, err := NewMiddleware(validator, ProductionHTTPS)
			if err != nil {
				t.Fatal(err)
			}
			r := authRequest("me", `{"token":"`+tokenVector+`"}`)
			r.Method = "GET"
			r.Header["Cookie"] = tc.cookies
			r.Header.Set("Authorization", "Bearer "+tokenVector)
			r.Header.Set("X-Session-Token", tokenVector)
			r.URL.RawQuery = "token=" + tokenVector
			w := httptest.NewRecorder()
			m.RequireAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("failed request reached next") })).ServeHTTP(w, r)
			checkFailure(t, w, tc.status, tc.message)
			if calls != tc.calls {
				t.Fatal("unexpected validator call count")
			}
		})
	}
}

func TestMiddlewareCancellation(t *testing.T) {
	for _, before := range []bool{true, false} {
		ctx, cancel := context.WithCancel(t.Context())
		calls := 0
		m, err := NewMiddleware(validateFunc(func(context.Context, string) (Principal, error) {
			calls++
			cancel()
			return Principal{1, "staff"}, nil
		}), ProductionHTTPS)
		if err != nil {
			t.Fatal(err)
		}
		want := 1
		if before {
			cancel()
			want = 0
		}
		w := &failedWriter{ResponseWriter: httptest.NewRecorder()}
		m.RequireAuth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Fatal("canceled request reached next") })).ServeHTTP(w, protectedRequest(ctx))
		cancel()
		if calls != want || w.statuses != 0 || w.writes != 0 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("unexpected canceled request behavior")
		}
	}
}

func TestMiddlewareConcurrentIdentities(t *testing.T) {
	const n = 32
	type marker struct{}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	entered := make(chan struct{}, n)
	release := make(chan struct{})
	identities := make(map[string]Principal, n)
	for i := range n {
		raw := [32]byte{byte(i)}
		token := base64.RawURLEncoding.EncodeToString(raw[:])
		role := "staff"
		if i%2 == 0 {
			role = "admin"
		}
		identities[token] = Principal{StaffID: int64(i + 1), Role: role}
	}
	if len(identities) != n {
		t.Fatal("duplicate fixture")
	}
	m, err := NewMiddleware(validateFunc(func(ctx context.Context, token string) (Principal, error) {
		p := identities[token]
		if ctx.Value(marker{}) != p {
			t.Error("validator received wrong context")
		}
		return p, nil
	}), ProductionHTTPS)
	if err != nil {
		t.Fatal(err)
	}
	next := m.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case entered <- struct{}{}:
		case <-ctx.Done():
			t.Error("failed to enter barrier")
			return
		}
		select {
		case <-release:
		case <-ctx.Done():
			t.Error("barrier timed out")
			return
		}
		if d, exists := r.Context().Deadline(); !exists || d != deadline {
			t.Error("lost request deadline")
		}
		want, marked := r.Context().Value(marker{}).(Principal)
		if got, ok := PrincipalFromContext(r.Context()); !marked || !ok || got != want {
			t.Error("wrong request principal or lost context")
		}
		w.WriteHeader(204)
	}))
	var wg sync.WaitGroup
	for token, want := range identities {
		wg.Go(func() {
			r := protectedRequest(context.WithValue(ctx, marker{}, want))
			r.Header.Set("Cookie", productionName+"="+token)
			r.Header.Set("X-Staff-ID", "999")
			spoofedRole := "admin"
			if want.Role == "admin" {
				spoofedRole = "staff"
			}
			r.Header.Set("X-Role", spoofedRole)
			w := httptest.NewRecorder()
			next.ServeHTTP(w, r)
			if _, ok := PrincipalFromContext(r.Context()); ok || w.Code != 204 || w.Result().Header.Get("Cache-Control") != "no-store" || len(w.Result().Header.Values("Set-Cookie")) != 0 {
				t.Error("unexpected middleware side effect")
			}
		})
	}
	for range n {
		select {
		case <-entered:
		case <-ctx.Done():
			wg.Wait()
			t.Fatal("not all downstream handlers entered")
		}
	}
	close(release)
	wg.Wait()
}
