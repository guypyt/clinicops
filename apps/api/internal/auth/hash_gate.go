package auth

import "context"

// HashGate limits synchronous password work across login and provisioning.
// Share one gate per process. Cancellation cannot interrupt a running hash.
type HashGate struct {
	slots chan struct{}
}

func NewHashGate() *HashGate {
	return &HashGate{slots: make(chan struct{}, 4)}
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
