//go:build integration

package integration_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const ownershipLabel = "clinicops.integration.suite"

var errOwnershipMismatch = errors.New("container identity or ownership label mismatch")

type postgresSuite struct {
	name        string // Unique container name, database name, and ownership label value.
	id          string
	address     string
	appPassword string
	restoreErr  error // Accessed only by sequential suite tests and their cleanup.
}

var suite postgresSuite

func TestMain(m *testing.M) {
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) (code int) {
	// This dedicated test process also runs pgx in-process. Isolate both pgx
	// and child commands from developer connection and migration settings.
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "PG") || strings.HasPrefix(key, "GOOSE_") || key == "DATABASE_URL" {
			if err := os.Unsetenv(key); err != nil {
				fmt.Fprintln(os.Stderr, "could not isolate database environment")
				return 1
			}
		}
	}

	setup, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	for _, tool := range []string{"docker", "goose"} {
		if _, err := exec.LookPath(tool); err != nil {
			fmt.Fprintln(os.Stderr, "required tool unavailable:", tool)
			return 1
		}
	}
	suite.name = "clinicops_it_" + strings.ToLower(rand.Text())
	// Pin a dynamically selected port in HostConfig. An empty published port
	// lets Docker choose a different mapping when the same container restarts.
	address, err := freeLoopbackAddress()
	if err != nil {
		fmt.Fprintln(os.Stderr, "select database port:", err)
		return 1
	}
	suite.address = address
	adminPassword := rand.Text()
	suite.appPassword = rand.Text()
	// Arm the fallback before create in case Docker creates the container
	// but the CLI loses the response containing its ID.
	defer suite.finish(&code)
	// The postgres:18 image declares /var/lib/postgresql as a volume.
	// Docker allocates an anonymous volume, retained across stop/start.
	id, err := command(setup, nil, []string{"POSTGRES_PASSWORD=" + adminPassword}, "docker",
		"create", "--pull=never", "--name", suite.name, "--label", ownershipLabel+"="+suite.name,
		"-p", suite.address+":5432", "-e", "POSTGRES_PASSWORD", "-e", "POSTGRES_DB="+suite.name, "postgres:18")
	if err != nil {
		fmt.Fprintln(os.Stderr, "create disposable PostgreSQL:", err)
		return 1
	}
	suite.id = id
	if err := suite.initialize(setup, adminPassword); err != nil {
		fmt.Fprintln(os.Stderr, "initialize disposable PostgreSQL:", err)
		return 1
	}
	cancel()
	return m.Run()
}

// Commands may emit credentials on failure. Return only process status or
// context errors, never subprocess diagnostics, arguments, SQL, or environment.
func command(ctx context.Context, input io.Reader, env []string, tool string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = input
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

func (s *postgresSuite) initialize(ctx context.Context, adminPassword string) error {
	if _, err := command(ctx, nil, nil, "docker", "start", s.id); err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	if err := s.verifyPort(ctx); err != nil {
		return err
	}
	if err := s.waitReady(ctx, s.connectionURL("postgres", adminPassword).String()); err != nil {
		return err
	}

	bootstrap, err := os.Open("../../db/bootstrap_roles.sql")
	if err != nil {
		return fmt.Errorf("open bootstrap SQL: %w", err)
	}
	defer bootstrap.Close()
	migratorPassword := rand.Text()
	// rand.Text uses the base32 alphabet, which is safe in these SQL literals.
	passwords := fmt.Sprintf("\nALTER ROLE clinicops_migrator PASSWORD '%s';\nALTER ROLE clinicops_app PASSWORD '%s';\n",
		migratorPassword, s.appPassword)
	_, err = s.psql(ctx, io.MultiReader(bootstrap, strings.NewReader(passwords)))
	if err != nil {
		return fmt.Errorf("bootstrap roles via psql: %w", err)
	}

	_, err = command(ctx, nil, []string{"PGPASSWORD=" + migratorPassword}, "goose",
		"-env=none", "-dir", "../../migrations", "postgres", s.connectionURL("clinicops_migrator", "").String(), "up")
	if err != nil {
		return fmt.Errorf("apply migrations as clinicops_migrator: %w", err)
	}
	versions, err := s.psql(ctx, strings.NewReader("SELECT string_agg(version_id::text, ',' ORDER BY version_id) FROM goose_db_version WHERE is_applied;"))
	if err != nil {
		return fmt.Errorf("read migration history: %w", err)
	}
	if versions != "0,1,2,3" {
		return errors.New("expected applied Goose versions 0 through 3")
	}
	fmt.Printf("Ready: %s PostgreSQL 18, Goose migration 3\n", s.name)
	return nil
}

func (s *postgresSuite) connectionURL(role, password string) *url.URL {
	user := url.User(role)
	if password != "" {
		user = url.UserPassword(role, password)
	}
	return &url.URL{Scheme: "postgres", User: user, Host: s.address, Path: "/" + s.name, RawQuery: "sslmode=disable"}
}

func (s *postgresSuite) psql(ctx context.Context, sql io.Reader) (string, error) {
	return command(ctx, sql, nil, "docker", "exec", "-i", s.id, "psql", "-XqAt", "-v", "ON_ERROR_STOP=1",
		"-U", "postgres", "-d", s.name)
}

func (s *postgresSuite) waitReady(parent context.Context, dsn string) error {
	ctx, cancel := context.WithTimeout(parent, 45*time.Second)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		attempt, stop := context.WithTimeout(ctx, 2*time.Second)
		conn, err := pgx.Connect(attempt, dsn)
		if err == nil {
			var version int
			err = conn.QueryRow(attempt, "SELECT current_setting('server_version_num')::int").Scan(&version)
			conn.Close(attempt)
			if err == nil {
				stop()
				if version/10000 != 18 {
					return fmt.Errorf("unexpected PostgreSQL version number %d", version)
				}
				return nil
			}
		}
		stop()
		select {
		case <-ctx.Done():
			return fmt.Errorf("authenticated TCP readiness: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

// The caller must still confirm that its own listener acquired the port.
func freeLoopbackAddress() (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return "", err
	}
	if address == "127.0.0.1:5432" {
		return "", errors.New("refusing the development PostgreSQL port")
	}
	return address, nil
}

func (s *postgresSuite) verifyPort(ctx context.Context) error {
	address, err := command(ctx, nil, nil, "docker", "port", s.id, "5432/tcp")
	if err != nil {
		return fmt.Errorf("inspect published port: %w", err)
	}
	if address != s.address {
		return fmt.Errorf("expected only the original loopback mapping %s", s.address)
	}
	return nil
}

// Inspect by immutable ID and validate the suite label before acting on state.
func (s *postgresSuite) ownedState(ctx context.Context, id string) (string, error) {
	info, err := command(ctx, nil, nil, "docker", "inspect", "--type", "container", "--format",
		`{{.Id}} {{index .Config.Labels "clinicops.integration.suite"}} {{.State.Status}}`, id)
	if err != nil {
		return "", fmt.Errorf("inspect container ownership: %w", err)
	}
	fields := strings.Fields(info)
	if len(fields) != 3 || fields[0] != id || fields[1] != s.name {
		return "", errOwnershipMismatch
	}
	return fields[2], nil
}

func (s *postgresSuite) stop(ctx context.Context) error {
	if s.restoreErr != nil {
		return s.restoreErr
	}
	state, err := s.ownedState(ctx, s.id)
	if err != nil {
		return err
	}
	if state != "running" {
		return fmt.Errorf("expected running container before outage, got %s", state)
	}
	if _, err := command(ctx, nil, nil, "docker", "stop", "--timeout", "10", s.id); err != nil {
		return fmt.Errorf("stop container: %w", err)
	}
	// docker stop waits for exit. Confirm the state on the same owned ID.
	state, err = s.ownedState(ctx, s.id)
	if err == nil && state != "exited" {
		return fmt.Errorf("expected stopped container, got %s", state)
	}
	return err
}

func (s *postgresSuite) ensureRunning(ctx context.Context) error {
	state, err := s.ownedState(ctx, s.id)
	if err != nil {
		return err
	}
	if state != "running" {
		if _, err := command(ctx, nil, nil, "docker", "start", s.id); err != nil {
			return fmt.Errorf("start original container: %w", err)
		}
		state, err = s.ownedState(ctx, s.id)
		if err != nil {
			return err
		}
		if state != "running" {
			return fmt.Errorf("container state after start: %s", state)
		}
	}
	return s.verifyPort(ctx)
}

// Only issue a runtime DSN to tests while the shared database is usable.
func (s *postgresSuite) runtimeDSN() (string, error) {
	if s.restoreErr != nil {
		return "", fmt.Errorf("suite database unavailable after restoration failure: %w", s.restoreErr)
	}
	return s.connectionURL("clinicops_app", s.appPassword).String(), nil
}

func (s *postgresSuite) restore() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err := s.ensureRunning(ctx)
	if err == nil {
		err = s.waitReady(ctx, s.connectionURL("clinicops_app", s.appPassword).String())
	}
	s.restoreErr = err
	return err
}

func (s *postgresSuite) registerRestoration(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		if err := s.restore(); err != nil {
			t.Errorf("restore suite database: %v", err)
		}
	})
}

func (s *postgresSuite) finish(code *int) {
	if err := s.remove(); err != nil {
		fmt.Fprintf(os.Stderr, "cleanup %s: %v\n", s.name, err)
		*code = 1
	}
}

func (s *postgresSuite) remove() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := s.id
	if id == "" {
		// Recover an ID only for this run's unique ownership label.
		match, err := command(ctx, nil, nil, "docker", "ps", "-aq", "--no-trunc", "--filter", "label="+ownershipLabel+"="+s.name)
		if err != nil || match == "" {
			return err
		}
		id = match
	}
	if _, err := s.ownedState(ctx, id); err != nil {
		return err
	}
	if _, err := command(ctx, nil, nil, "docker", "rm", "-fv", id); err != nil {
		return fmt.Errorf("remove container and anonymous volume: %w", err)
	}
	fmt.Printf("Removed %s and its anonymous volume\n", s.name)
	return nil
}
