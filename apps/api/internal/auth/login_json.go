package auth

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"strings"
)

type loginRequest struct {
	Email    *string `json:"email"`
	Password *string `json:"password"`
}

func acceptsLoginJSON(h http.Header) bool {
	types := h.Values("Content-Type")
	if len(types) != 1 || len(h.Values("Content-Encoding")) != 0 {
		return false
	}
	raw := types[0]
	// MIME parsing also accepts Unicode whitespace, spaces around '=' and
	// repeated identical parameters. Match only the approved HTTP grammar.
	for i := range raw {
		if raw[i] >= 0x80 {
			return false
		}
	}
	media, param, hasParam := strings.Cut(raw, ";")
	if !strings.EqualFold(strings.Trim(media, " \t"), "application/json") {
		return false
	}
	if !hasParam {
		return true
	}
	param = strings.Trim(param, " \t")
	return strings.EqualFold(param, "charset=utf-8") || strings.EqualFold(param, `charset="utf-8"`)
}

func readLogin(w http.ResponseWriter, r *http.Request) (loginRequest, int) {
	if !acceptsLoginJSON(r.Header) {
		return loginRequest{}, http.StatusUnsupportedMediaType
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return loginRequest{}, http.StatusRequestEntityTooLarge
	}
	if err != nil || r.Context().Err() != nil {
		return loginRequest{}, http.StatusBadRequest
	}
	// v2 rejects duplicate names, invalid Unicode and trailing values by
	// default. Pointers distinguish empty strings from null or missing fields.
	var request loginRequest
	if err := json.Unmarshal(body, &request, json.RejectUnknownMembers(true)); err != nil || request.Email == nil || request.Password == nil {
		return loginRequest{}, http.StatusBadRequest
	}
	return request, 0
}
