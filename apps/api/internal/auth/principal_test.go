package auth

import (
	"context"
	"testing"
	"time"
)

func TestPrincipalContext(t *testing.T) {
	parent, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	parent = context.WithValue(parent, "user", "unrelated")
	if _, ok := PrincipalFromContext(parent); ok {
		t.Fatal("string key supplied an identity")
	}
	original := Principal{StaffID: 7, Role: "staff"}
	ctx := withPrincipal(parent, original)
	p, ok := PrincipalFromContext(ctx)
	deadline, _ := parent.Deadline()
	if d, exists := ctx.Deadline(); !exists || d != deadline || !ok || p != original || ctx.Value("user") != "unrelated" {
		t.Fatal("identity or parent context lost")
	}
	p.Role = "admin"
	if again, _ := PrincipalFromContext(ctx); again != original {
		t.Fatal("stored identity mutated")
	}
	if _, ok := PrincipalFromContext(parent); ok {
		t.Fatal("identity leaked to parent")
	}
	cancel()
	if ctx.Err() != context.Canceled {
		t.Fatal("cancellation not inherited")
	}
}
