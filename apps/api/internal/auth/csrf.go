package auth

import (
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

// TrustedOrigin represents one validated browser origin. Its zero value denies
// every request. Origin checks protect browser requests from CSRF. Non-browser
// clients can supply arbitrary headers.
type TrustedOrigin struct{ value string }

func (o TrustedOrigin) Accepts(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return o.value != "" && len(values) == 1 && values[0] == o.value
}

// ParseTrustedOrigin validates startup configuration for unsafe endpoints.
func ParseTrustedOrigin(raw string, policy CookiePolicy) (TrustedOrigin, bool) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme+"://"+u.Host != raw || !canonicalHost(u.Hostname()) {
		return TrustedOrigin{}, false
	}
	if !(policy == ProductionHTTPS && u.Scheme == "https" || policy == DevelopmentHTTP && u.Scheme == "http") {
		return TrustedOrigin{}, false
	}
	host := u.Hostname()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != port ||
			(port == "443" && u.Scheme == "https") || (port == "80" && u.Scheme == "http") {
			return TrustedOrigin{}, false
		}
		host += ":" + port
	}
	if host != u.Host {
		return TrustedOrigin{}, false
	}
	return TrustedOrigin{value: raw}, true
}

// Require canonical IP literals or lower-case ASCII DNS labels. Reject
// numeric final labels that browsers can reinterpret as legacy IPv4 forms.
func canonicalHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Zone() == "" && !addr.Is4In6() && addr.String() == host
	}
	if len(host) > 253 {
		return false
	}
	var last string
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
		last = label
	}
	if strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "" {
		return false
	}
	return strings.Trim(last, "0123456789") != ""
}
