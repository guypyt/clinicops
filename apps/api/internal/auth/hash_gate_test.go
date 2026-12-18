package auth

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testGate(t testing.TB, capacity int) *HashGate {
	t.Helper()
	g, err := NewHashGate(capacity)
	if err != nil || cap(g.slots) != capacity {
		t.Fatal("incorrect gate capacity")
	}
	return g
}

func TestHashGateRejectsInvalidCapacity(t *testing.T) {
	for _, n := range []int{-1, 0, 5, 1000} {
		if gate, err := NewHashGate(n); gate != nil || err == nil {
			t.Fatal("invalid gate capacity accepted")
		}
	}
}

func occupyHashGate(t *testing.T, gate *HashGate, ctx context.Context) func() {
	t.Helper()
	entered := make(chan struct{}, cap(gate.slots))
	release := make(chan struct{})
	var wg sync.WaitGroup
	unblock := sync.OnceFunc(func() {
		close(release)
		wg.Wait()
	})
	t.Cleanup(unblock)
	for range cap(gate.slots) {
		wg.Go(func() {
			err := gate.Run(ctx, func() error {
				entered <- struct{}{}
				<-release
				return nil
			})
			if err != nil {
				t.Error("admitted computation failed")
			}
		})
	}
	timeout := time.After(5 * time.Second)
	for range cap(gate.slots) {
		select {
		case <-entered:
		case <-timeout:
			t.Fatal("gate did not fill")
		}
	}
	return unblock
}

func TestHashGateCapacityAndCancellation(t *testing.T) {
	for _, capacity := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprint(capacity), func(t *testing.T) {
			gate := testGate(t, capacity)
			ctx, cancel := context.WithCancel(t.Context())
			unblock := occupyHashGate(t, gate, ctx)
			cancel()
			rejected := make(chan error, 1)
			go func() {
				rejected <- gate.Run(t.Context(), func() error {
					t.Error("extra computation entered before running work finished")
					return nil
				})
			}()
			select {
			case err := <-rejected:
				if err != ErrHashCapacityExceeded {
					t.Fatal("expected immediate capacity rejection")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("extra operation waited for a slot")
			}
			unblock()
			if len(gate.slots) != 0 {
				t.Fatal("slots retained after work completed")
			}
			if err := gate.Run(t.Context(), func() error { return nil }); err != nil {
				t.Fatal("gate not reusable")
			}
		})
	}
}

func TestHashGateErrorRelease(t *testing.T) {
	gate := testGate(t, 4)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := gate.Run(ctx, func() error {
		t.Fatal("started canceled work")
		return nil
	})
	if err != context.Canceled {
		t.Fatal("expected cancellation")
	}
	failure := errors.New("synthetic computation failure")
	for range 5 {
		if err := gate.Run(t.Context(), func() error { return failure }); err != failure || len(gate.slots) != 0 {
			t.Fatal("error lost or slot retained")
		}
	}
}

func BenchmarkConcurrentPasswordVerification(b *testing.B) {
	for _, workers := range []int{1, 2, 4} {
		b.Run(fmt.Sprintf("workers=%d", workers), func(b *testing.B) {
			gate := testGate(b, 4)
			var active, peak, completed atomic.Int64
			var latency atomic.Int64
			var ready, done sync.WaitGroup
			start := make(chan struct{})
			ready.Add(workers)
			for worker := range workers {
				done.Go(func() {
					ready.Done()
					<-start
					for i := worker; i < b.N; i += workers {
						began := time.Now()
						err := gate.Run(b.Context(), func() error {
							n := active.Add(1)
							defer active.Add(-1)
							for old := peak.Load(); n > old; old = peak.Load() {
								if peak.CompareAndSwap(old, n) {
									break
								}
							}
							match, err := VerifyPassword(vectorPassword, vectorPHC)
							if err != nil || !match {
								return ErrPasswordHashing
							}
							return nil
						})
						if err != nil {
							b.Error("verification failed")
							return
						}
						latency.Add(time.Since(began).Nanoseconds())
						completed.Add(1)
					}
				})
			}
			ready.Wait()
			b.ReportAllocs()
			b.ResetTimer()
			close(start)
			done.Wait()
			b.StopTimer()
			if completed.Load() != int64(b.N) {
				b.Fatal("incomplete benchmark")
			}
			b.ReportMetric(float64(peak.Load()), "peak-active")
			b.ReportMetric(float64(latency.Load())/float64(b.N)/1e6, "ms/verification")
			b.ReportMetric(b.Elapsed().Seconds(), "wall-s")
			b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "verifications/s")
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			b.ReportMetric(float64(mem.HeapAlloc)/(1<<20), "end-heap-MiB")
			live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
			metrics.Read(live)
			b.ReportMetric(float64(live[0].Value.Uint64())/(1<<20), "last-GC-live-MiB")
			runtime.GC()
			runtime.ReadMemStats(&mem)
			b.ReportMetric(float64(mem.HeapAlloc)/(1<<20), "post-GC-MiB")
		})
	}
}
