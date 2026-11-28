"""Run the migration checks in a fresh local PostgreSQL 18 container."""
import os
from pathlib import Path
import secrets
import subprocess
import sys
import time

HERE = Path(__file__).resolve().parent
MIGRATIONS = HERE.parents[1] / "migrations"
APP = "clinicops_app"
MIGRATOR = "clinicops_migrator"


def run(args, *, sql=None, env=None):
    result = subprocess.run(args, input=sql, text=True, capture_output=True,
                            env=env, timeout=90)
    if result.returncode:
        # Never echo the environment, input SQL, or connection string.
        raise RuntimeError(result.stderr.strip() or f"{args[0]} failed")
    return result.stdout.strip()


def equal(actual, expected, check):
    if actual != expected:
        raise RuntimeError(f"{check}: expected {expected!r}, got {actual!r}")


def overlap_race(psql, resource, finish, slot):
    # Both transactions insert into the same slot. Exactly one foreign key
    # matches so a failure identifies the particular exclusion constraint.
    def booking(patient, doctor):
        return ("INSERT INTO appointments(patient_id,doctor_id,starts_at,ends_at,created_by) "
                f"VALUES ({patient},{doctor},DATE '2040-01-01'+{slot},"
                f"DATE '2040-01-01'+{slot}+interval '1 hour',1);")

    def client(label):
        return subprocess.Popen(psql(APP, label=label), stdin=subprocess.PIPE,
                                stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)

    holder = client("verify_holder")
    waiter = None
    try:
        holder.stdin.write("BEGIN;\n" + booking(1, 1) + "\nSELECT 'ready';\n")
        holder.stdin.flush()
        deadline = time.monotonic() + 20
        # Observe the open transaction before sending the second insert.
        while run(psql(APP), sql="SELECT count(*) FROM pg_stat_activity WHERE "
                 "application_name='verify_holder' AND state='idle in transaction' "
                 "AND query LIKE '%ready%';") != "1":
            if holder.poll() is not None or time.monotonic() >= deadline:
                raise RuntimeError("holder did not reach the transaction barrier")
            time.sleep(.05)
        insert = booking(2, 1) if resource == "doctor" else booking(1, 2)
        constraint = f"appointments_{resource}_no_overlap"
        waiter = client("verify_waiter")
        waiter_sql = insert
        if finish == "COMMIT":
            waiter_sql = ((HERE / "assertions.sql").read_text() +
                          f"\nSELECT pg_temp.reject($q${insert}$q$, '23P01', '{constraint}');")
        waiter.stdin.write(waiter_sql + "\n")
        waiter.stdin.flush()
        deadline = time.monotonic() + 20
        while run(psql(APP), sql="""SELECT count(*) FROM pg_stat_activity w
            JOIN pg_stat_activity h ON h.pid = ANY(pg_blocking_pids(w.pid))
            WHERE w.application_name='verify_waiter' AND h.application_name='verify_holder';""") != "1":
            if waiter.poll() is not None or time.monotonic() >= deadline:
                raise RuntimeError(f"{resource} waiter did not block on the holder")
            time.sleep(.05)
        _, error = holder.communicate(f"{finish};\n", timeout=15)
        if holder.returncode:
            raise RuntimeError(error)
        _, error = waiter.communicate(timeout=15)
        if waiter.returncode:
            raise RuntimeError(error)
        winner = run(psql(APP), sql=f"""SELECT patient_id || '/' || doctor_id FROM appointments
            WHERE starts_at = DATE '2040-01-01' + {slot};""")
        expected = "1/1"
        if finish == "ROLLBACK":
            expected = "2/1" if resource == "doctor" else "1/2"
        equal(winner, expected, f"{resource} winner after {finish}")
        print(f"PASS concurrent {resource} overlap, holder {finish}", flush=True)
    finally:
        for process in (holder, waiter):
            if process is not None and process.poll() is None:
                process.kill()
                process.communicate()


def verify(container, db, password):
    def psql(role, *, label="verify"):
        return ["docker", "exec", "-i", "-e", f"PGAPPNAME={label}", container,
                "psql", "-XqAt", "-v", "ON_ERROR_STOP=1", "-U", role, "-d", db]

    for _ in range(120):
        # TCP is only available after the image's initialization server exits.
        ready = subprocess.run(["docker", "exec", container, "pg_isready", "-h",
                                "127.0.0.1", "-U", "postgres", "-d", db], capture_output=True)
        if ready.returncode == 0:
            break
        time.sleep(.5)
    else:
        raise RuntimeError("disposable PostgreSQL did not become ready")
    version = run(psql("postgres"), sql="SHOW server_version_num;")
    equal(int(version) // 10000, 18, "PostgreSQL major version")
    print("Server:", run(psql("postgres"), sql="SHOW server_version;"), flush=True)
    print(run(["goose", "-version"]), flush=True)
    # Use the image's local socket inside this container for app-role sessions.
    # Only the migrator needs a test password for Goose's loopback TCP connection.
    bootstrap = (HERE.parents[1] / "db" / "bootstrap_roles.sql").read_text()
    run(psql("postgres"), sql=bootstrap)
    run(psql("postgres"), sql=bootstrap)
    print("PASS repeatable database role bootstrap", flush=True)
    run(psql("postgres"), sql=f"ALTER ROLE clinicops_migrator PASSWORD '{password}';")
    login = run(psql(APP), sql="SELECT session_user || '/' || current_user;")
    equal(login, f"{APP}/{APP}", "runtime login")
    host, port = run(["docker", "port", container, "5432/tcp"]).split(":")
    equal(host, "127.0.0.1", "loopback binding")
    env = {key: value for key, value in os.environ.items()
           if not key.startswith(("PG", "GOOSE_"))}
    env["PGPASSWORD"] = password
    goose = ["goose", "-env=none", "-dir", str(MIGRATIONS), "postgres",
             f"host={host} port={int(port)} dbname={db} user={MIGRATOR} sslmode=disable"]
    def applied_versions():
        return run(psql(MIGRATOR), sql="""
            SELECT string_agg(version_id::text, ',' ORDER BY version_id)
            FROM goose_db_version WHERE is_applied;
        """)

    equal(run(psql(MIGRATOR), sql="SELECT count(*) FROM pg_tables WHERE schemaname='public';"), "0", "empty database")
    run(goose + ["status"], env=env)
    equal(applied_versions(), "0", "Goose baseline")
    for stage in ("clean", "reapply"):
        run(goose + ["up-to", "3"], env=env)
        equal(applied_versions(), "0,1,2,3", stage)
        run(psql(APP), sql=(HERE / "assertions.sql").read_text() + (HERE / "schema.sql").read_text())
        print(f"PASS {stage} UP to 3, schema, ownership and privileges", flush=True)
        if stage == "clean":
            run(goose + ["down-to", "0"], env=env)
            equal(applied_versions(), "0", "Goose DOWN")
            equal(run(psql(MIGRATOR), sql="SELECT tablename FROM pg_tables WHERE schemaname='public';"),
                  "goose_db_version", "business tables removed")
            equal(run(psql(MIGRATOR), sql="SELECT count(*) FROM pg_extension WHERE extname='btree_gist';"),
                  "1", "btree_gist retained")
            print("PASS DOWN to 0, business tables removed, btree_gist retained", flush=True)
    script = (HERE / "assertions.sql").read_text() + (HERE / "behavior.sql").read_text()
    for line in run(psql(APP), sql=script).splitlines():
        if line.startswith("PASS "):
            print(line, flush=True)
    for i, resource in enumerate(("doctor", "patient")):
        for j, finish in enumerate(("COMMIT", "ROLLBACK")):
            overlap_race(psql, resource, finish, 2 * i + j)


def main():
    db = "clinicops_verify_" + secrets.token_hex(8)
    password = secrets.token_hex(32)
    admin_password = secrets.token_hex(32)
    env = dict(os.environ, POSTGRES_PASSWORD=admin_password)
    container = None
    try:
        container = run(["docker", "run", "--detach", "--pull=never", "--name", db,
                         "--tmpfs", "/var/lib/postgresql", "-p", "127.0.0.1::5432",
                         "-e", "POSTGRES_PASSWORD", "-e", f"POSTGRES_DB={db}", "postgres:18"], env=env)
        verify(container, db, password)
    except Exception as exc:
        print(str(exc).replace(password, "[redacted]").replace(admin_password, "[redacted]"),
              file=sys.stderr)
        return 1
    finally:
        if container:
            run(["docker", "rm", "-fv", container])
    return 0


if __name__ == "__main__":
    sys.exit(main())
