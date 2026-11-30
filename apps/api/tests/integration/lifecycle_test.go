//go:build integration

package integration_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestInterruptedDatabaseRecovery(t *testing.T) {
	verifyLogin := func(t *testing.T) {
		t.Helper()
		var role, db string
		err := runtimePool(t).QueryRow(operationContext(t), "SELECT current_user, current_database()").Scan(&role, &db)
		if err != nil || role != "clinicops_app" || db != suite.name {
			t.Fatal("could not verify runtime login to the original database")
		}
	}
	if !t.Run("before outage", verifyLogin) {
		t.FailNow()
	}
	t.Run("interrupted restart", func(t *testing.T) {
		suite.registerRestoration(t)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		if err := suite.stop(ctx); err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := suite.ensureRunning(ctx); !errors.Is(err, context.Canceled) {
			t.Fatal("expected canceled restart")
		}
		// Return with PostgreSQL stopped. Only the registered cleanup restarts it.
	})
	if state, err := suite.ownedState(operationContext(t), suite.id); err != nil || state != "running" {
		t.Fatal("original owned container was not restored")
	}
	if err := suite.verifyPort(operationContext(t)); err != nil {
		t.Fatal(err)
	}
	verifyLogin(t)
	t.Logf("cleanup restored %s on %s and authenticated clinicops_app", suite.id, suite.address)
}

func TestFailedRestorationBlocksDatabaseUse(t *testing.T) {
	// Exercise a restoration refusal on a copy without poisoning the real suite.
	copy := suite
	copy.name += "_wrong"
	if err := copy.restore(); !errors.Is(err, errOwnershipMismatch) {
		t.Fatal("expected restoration to reject the ownership label")
	}
	if dsn, err := copy.runtimeDSN(); dsn != "" || !errors.Is(err, errOwnershipMismatch) {
		t.Fatal("failed restoration did not block the next runtime connection")
	}
	suite.registerRestoration(t)
	copy.name = suite.name // Ownership is valid again, but the restore failure still blocks reuse.
	if err := copy.stop(operationContext(t)); !errors.Is(err, copy.restoreErr) {
		t.Fatal("failed restoration did not block the next outage")
	}
}

func TestSIGTERMFallback(t *testing.T) {
	readyFile := filepath.Join(t.TempDir(), "ready")
	// Ignored signals survive exec. The shell and sleep are one owned PID.
	cmd := exec.Command("/bin/sh", "-c", `trap '' TERM; : > "$1"; exec /bin/sleep 60`, "ignore-term", readyFile)
	cmd.Env = []string{}
	child := startChild(t, cmd, "")
	child.poll(t, operationContext(t), "SIGTERM handler installed", func() (bool, string) {
		_, err := os.Stat(readyFile)
		return err == nil, "checking readiness marker"
	})
	err := child.shutdown(100 * time.Millisecond)
	if !errors.Is(err, errGraceExpired) {
		t.Fatalf("expected forced shutdown after grace period, got %v", err)
	}
	select {
	case <-child.done:
	default:
		t.Fatal("shutdown returned before Wait completed")
	}
	var exitErr *exec.ExitError
	if !errors.As(child.waitErr, &exitErr) || exitErr.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatal("Wait did not report SIGKILL")
	}
	t.Log(err)
}

func TestStopRejectsOwnershipMismatch(t *testing.T) {
	for _, field := range []string{"id", "label"} {
		t.Run(field, func(t *testing.T) {
			copy := suite
			if field == "id" {
				// Docker resolves this prefix, but it is not the exact recorded ID.
				copy.id = suite.id[:len(suite.id)-1]
			} else {
				copy.name += "_wrong"
			}
			suite.registerRestoration(t)
			if err := copy.stop(operationContext(t)); !errors.Is(err, errOwnershipMismatch) {
				t.Fatalf("expected ownership refusal for %s, got %v", field, err)
			}
			if state, err := suite.ownedState(operationContext(t), suite.id); err != nil || state != "running" {
				t.Fatal("owned database did not remain running")
			}
		})
	}
}

func TestAPIPortConflict(t *testing.T) {
	binary := buildAPI(t)
	var requests atomic.Int32
	decoy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"ready"}`)
	}))
	t.Cleanup(decoy.Close)
	address := decoy.Listener.Addr().String()
	child := startAPI(t, binary, address)
	err := child.confirmListener(operationContext(t), probeClient(t), address)
	switch {
	case errors.Is(err, errBindFailed) && requests.Load() == 0:
		t.Log("occupied port rejected at bind before probes")
	case errors.Is(err, errUnverifiedPeer) && requests.Load() == 1:
		t.Log("wildcard bind succeeded; decoy's HTTP 200 was rejected before baseline")
	default:
		t.Fatalf("unexpected port conflict outcome: %v, decoy requests %d", err, requests.Load())
	}
}

func TestCleanupFailureExitCode(t *testing.T) {
	copy := suite
	copy.name += "_wrong"
	code := func() (code int) {
		defer copy.finish(&code)
		return 0
	}()
	if code == 0 {
		t.Fatal("cleanup failure preserved successful suite exit code")
	}
	if state, err := suite.ownedState(operationContext(t), suite.id); err != nil || state != "running" {
		t.Fatal("owned database did not survive refused removal")
	}
	t.Logf("refused removal changed success to exit code %d", code)
}
