package auth

import "context"

type principalContextKey struct{}

func (p Principal) valid() bool {
	return p.StaffID > 0 && (p.Role == "staff" || p.Role == "admin")
}

func withPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, p)
}

// PrincipalFromContext returns the identity at validation time. Authorization
// may change during the request.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalContextKey{}).(Principal)
	return p, ok
}
