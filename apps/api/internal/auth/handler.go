package auth

import (
	"context"
	"encoding/json/v2"
	"errors"
	"net/http"
	"strings"
)

type LoginService interface {
	Login(context.Context, string, string) (LoginResult, error)
	Logout(context.Context, string) error
}

type Handler struct {
	service LoginService
	cookies CookiePolicy
	origin  TrustedOrigin
	limiter *IPLimiter
}

// NewHandler receives trusted startup configuration and a process-wide limiter.
func NewHandler(service LoginService, cookies CookiePolicy, origin string, limiter *IPLimiter) (*Handler, error) {
	trusted, ok := ParseTrustedOrigin(origin, cookies)
	if !ok || nilDependency(service) ||
		limiter == nil || limiter.now == nil || limiter.peers == nil {
		return nil, errors.New("invalid authentication handler configuration")
	}
	return &Handler{service: service, cookies: cookies, origin: trusted, limiter: limiter}, nil
}

type identityResponse struct {
	ID   int64  `json:"id"`
	Role string `json:"role"`
}

type errorResponse struct {
	Error string `json:"error"`
}

func (h *Handler) accept(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "no-store")
	if requestEnded(w, r) {
		return false
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		reject(w, http.StatusMethodNotAllowed)
		return false
	}
	if !h.origin.Accepts(r) {
		reject(w, http.StatusForbidden)
		return false
	}
	return true
}

// A canceled request may already have disconnected. Do not attempt a write.
// A deadline on a still-connected request gets the usual unavailable response.
func requestEnded(w http.ResponseWriter, r *http.Request) bool {
	err := r.Context().Err()
	if errors.Is(err, context.DeadlineExceeded) {
		reject(w, http.StatusServiceUnavailable)
	}
	return err != nil
}

// Login handles POST /auth/login. Register both handlers by path so they
// also control no-store and Allow on method rejections.
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	if !h.accept(w, r) {
		return
	}
	ip, err := peerIP(r.RemoteAddr)
	if err != nil {
		reject(w, http.StatusBadRequest)
		return
	}
	if !h.limiter.allow(ip) {
		reject(w, http.StatusTooManyRequests)
		return
	}
	request, status := readLogin(w, r)
	if requestEnded(w, r) {
		return
	}
	if status != 0 {
		reject(w, status)
		return
	}

	result, err := h.service.Login(r.Context(), *request.Email, *request.Password)
	if requestEnded(w, r) {
		return
	}
	if err != nil {
		serviceFailure(w, err)
		return
	}
	p := result.Principal
	year := result.ExpiresAt.UTC().Year()
	if _, err := HashSessionToken(result.Token); err != nil || !p.valid() || year < 1601 || year > 9999 {
		reject(w, http.StatusInternalServerError)
		return
	}
	response := identityResponse{ID: p.StaffID, Role: p.Role}
	h.cookies.issue(w, result)
	writeJSON(w, http.StatusOK, response)
}

// Me returns the identity already validated by RequireAuth.
func (h *Handler) Me(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	p, ok := PrincipalFromContext(r.Context())
	if !ok || !p.valid() {
		reject(w, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, identityResponse{ID: p.StaffID, Role: p.Role})
}

// Logout handles POST /auth/logout without requiring a live session.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if !h.accept(w, r) {
		return
	}
	token, found, duplicate := h.cookies.sessionCookie(r)
	if duplicate {
		reject(w, http.StatusBadRequest)
		return
	}
	if found {
		err := h.service.Logout(r.Context(), token)
		if requestEnded(w, r) {
			return
		}
		if err != nil {
			serviceFailure(w, err)
			return
		}
	}
	h.cookies.clear(w)
	w.WriteHeader(http.StatusNoContent)
}

func serviceFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidCredentials):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "invalid credentials"})
	case errors.Is(err, ErrInvalidSession):
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "invalid session"})
	case errors.Is(err, ErrLoginRateLimited):
		reject(w, http.StatusTooManyRequests)
	case errors.Is(err, ErrHashCapacityExceeded), errors.Is(err, ErrAuthUnavailable),
		errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		reject(w, http.StatusServiceUnavailable)
	default:
		// Includes persistence failures, collisions and unknown errors.
		reject(w, http.StatusInternalServerError)
	}
}

func reject(w http.ResponseWriter, status int) {
	message := strings.ToLower(http.StatusText(status))
	if status == http.StatusBadRequest {
		message = "invalid request"
	}
	writeJSON(w, status, errorResponse{Error: message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The response is committed. A write failure cannot undo a session or
	// be retried safely, and the underlying error may contain sensitive data.
	if err := json.MarshalWrite(w, body); err != nil {
		return
	}
}
