package auth

import (
	"context"
	"errors"
	"net/http"
	"reflect"
)

type SessionValidator interface {
	ValidateSession(context.Context, string) (Principal, error)
}

type Middleware struct {
	service SessionValidator
	cookies CookiePolicy
}

func nilDependency(v any) bool {
	value := reflect.ValueOf(v)
	switch value.Kind() {
	case reflect.Invalid:
		return true
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return value.IsNil()
	default:
		return false
	}
}

func NewMiddleware(service SessionValidator, cookies CookiePolicy) (*Middleware, error) {
	if nilDependency(service) || cookies.cookie().Name == "" {
		return nil, errors.New("invalid authentication middleware configuration")
	}
	return &Middleware{service: service, cookies: cookies}, nil
}

// RequireAuth validates the configured cookie on each request. A missing
// downstream handler is a composition error and must fail before serving.
func (m *Middleware) RequireAuth(next http.Handler) http.Handler {
	if nilDependency(next) {
		panic("auth: missing protected handler")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if requestEnded(w, r) {
			return
		}
		token, found, duplicate := m.cookies.sessionCookie(r)
		if !found || duplicate {
			serviceFailure(w, ErrInvalidSession)
			return
		}
		p, err := m.service.ValidateSession(r.Context(), token)
		if requestEnded(w, r) {
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, ErrInvalidSession):
				serviceFailure(w, ErrInvalidSession)
			case errors.Is(err, ErrAuthUnavailable), errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
				reject(w, http.StatusServiceUnavailable)
			default:
				reject(w, http.StatusInternalServerError)
			}
			return
		}
		if !p.valid() {
			reject(w, http.StatusInternalServerError)
			return
		}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), p)))
	})
}
