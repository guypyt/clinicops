package auth

import (
	"context"
	"errors"
)

// HashGate limits synchronous password work across login and provisioning.
// Share one gate per process. Cancellation cannot interrupt a running hash.
type HashGate struct {
	slots chan struct{}
}

func NewHashGate(capacity int) (*HashGate, error) {
	if capacity < 1 || capacity > 4 {
		return nil, errors.New("invalid password hashing capacity")
	}
	return &HashGate{slots: make(chan struct{}, capacity)}, nil
}

// Run admits work immediately or returns ErrHashCapacityExceeded.
func (g *HashGate) Run(ctx context.Context, work func() error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		return ErrHashCapacityExceeded
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return work()
}
