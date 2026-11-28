# ClinicOps database design

## Scope and decision status

ClinicOps uses one Go API process and PostgreSQL 18 for one branch with five staff. Scheduling owns appointment commands and their audit trail. Staff authentication owns credentials and sessions. Patient and doctor records supply stable identities to scheduling. These are responsibilities within the modular monolith. Use only synthetic patient data in development, examples and verification.

Goose migrations 1–3 define the six MVP tables. The policy table below identifies the guarantees in those migrations and the checks the Go service must implement. The transaction protocols specify requirements for future Go commands. The current health endpoint checks that the API process responds.

**Architecture check.** ADR-001 explicitly assumes one branch. Neither the ADR nor the overview requires a branch table or `branch_id`. Omitting both fits the MVP. Revisit scope with the owner before supporting another branch. ADR-001 also requires server-side sessions and an outbox when notifications ship. The repository provides PostgreSQL 18 for local development through Compose. The API has yet to use these tables. [ADR-001](../adr/001-architecture-selection.md) · [Architecture overview](overview.md) · [Local database configuration](../../compose.yaml)

## Schema and relationships

Every `id` is an approved `BIGINT` identity primary key. All foreign keys below reference that key and use `ON DELETE RESTRICT`. Every event or appointment timestamp uses `TIMESTAMPTZ`, and `date_of_birth` uses `DATE`. Finite statuses use `TEXT` with a database `CHECK`. In the mapping below, `?` means nullable. Other MVP columns are `NOT NULL`. The outbox row is a proposal. Unless a default is listed, the writer supplies the value or leaves an optional field null.

| Table | Columns in addition to the identity key | Relationships and purpose |
| --- | --- | --- |
| `staff` | `email TEXT`, `password_hash TEXT`, `full_name TEXT`, `role TEXT`, `is_active BOOLEAN`, `created_at`, `updated_at` | One staff member can have many sessions, create appointments and author audit events. |
| `patients` | `hn TEXT`, `full_name TEXT`, `phone TEXT?`, `email TEXT?`, `date_of_birth DATE?`, `notes TEXT?`, `created_at`, `updated_at` | One patient can have many appointments. Text preserves leading zeroes in identifiers and phone numbers. |
| `doctors` | `full_name TEXT`, `specialty TEXT`, `license_number TEXT?`, `email TEXT?`, `phone TEXT?`, `is_active BOOLEAN`, `deactivated_at?`, `created_at`, `updated_at` | One doctor can attend many appointments. Deactivation preserves their history. |
| `appointments` | `patient_id BIGINT`, `doctor_id BIGINT`, `starts_at`, `ends_at`, `status TEXT`, `notes TEXT?`, `checked_in_at?`, `completed_at?`, `cancelled_at?`, `cancel_reason TEXT?`, `created_by BIGINT`, `created_at`, `updated_at` | References `patients`, `doctors` and `staff` (creator). Keep the same appointment and creator across reschedules. |
| `sessions` | `staff_id BIGINT`, `token_hash BYTEA`, `expires_at`, `revoked_at?`, `ip_address INET?`, `user_agent TEXT?`, `created_at` | References `staff`. Server-side state for one issued token. |
| `appointment_audit_logs` | `appointment_id BIGINT`, `actor_staff_id BIGINT?`, `action TEXT`, `before_state JSONB?`, `after_state JSONB`, `reason TEXT?`, `created_at` | References `appointments` and the acting `staff` member. A creation event has no prior state. |
| `notification_outbox` (deferred) | `appointment_id BIGINT`, `event_type TEXT`, `channel TEXT`, `payload JSONB`, `idempotency_key TEXT`, `status TEXT`, `attempt_count INTEGER`, `next_retry_at?`, `locked_by TEXT?`, `locked_until?`, `last_error TEXT?`, `sent_at?`, `created_at`, `updated_at` | References `appointments`. Future delivery work for a committed appointment event. |

### Approved migration policies

| Policy | Enforced by PostgreSQL in versions 1–3 | Required of the future Go service |
| --- | --- | --- |
| 1. Nullability and defaults | The schema table above lists nullable fields. All six primary keys are generated identities. Creation and initial update times default to `now()`, new staff and doctors default to active, and new appointments default to `booked`. Doctor deactivation time is null exactly while the doctor is active. | Supply required fields, preserve optional nulls and maintain `updated_at` on later writes. |
| 2. Data normalization | Staff email must equal `lower(btrim(email))` and patient HN must equal `upper(btrim(hn))`. Both are nonempty and unique. Names, doctor specialty and any supplied license must be trimmed and nonempty. A present license is unique. Optional text with a nonempty check accepts SQL NULL and rejects empty or space-only strings. Patient phone numbers may be shared. | Normalize identifiers and names before writing and apply the same email normalization at login. Convert optional text that is empty after trimming to SQL NULL. PostgreSQL's default `btrim` removes ordinary spaces and its checks do not rewrite input. |
| 3. Appointment rules | A slot must have positive duration. Separate exclusions protect doctor and patient schedules. Status determines the required lifecycle timestamps. When check-in is present, completion or cancellation must occur at or after check-in. Cancellation requires a nonempty reason and other statuses require a null reason. | On booking or rescheduling, compare the requested new `starts_at` with the current instant after acquiring the relevant lock. Reject a start in the past. Existing appointments remain valid as time passes. Enforce the transition and stale-request rules below. |
| 4. Session security | The password hash field must be nonempty. Each token digest is unique and exactly 32 bytes. Expiry must follow creation, and revocation cannot precede creation. | Hash passwords with Argon2id. Generate each token from 32 cryptographically random bytes and store only its SHA-256 digest. Set absolute expiry to issuance plus eight hours. Requests never extend it. Reject expired or revoked sessions and sessions for inactive staff. |
| 5. RBAC | The staff role check accepts only `admin` and `staff`. | Enforce the [application permission matrix](#application-permission-matrix) in Go. |
| 6. Audit policy | `clinicops_migrator` owns the tables. On the audit table `clinicops_app` has only SELECT and INSERT. The five permitted actions are `created`, `rescheduled`, `checked_in`, `completed` and `cancelled`. Every action requires an after-state JSON object. Creation requires SQL NULL for the prior state and all other actions require a prior-state object. | Authorize audit reads, build the approved per-action snapshots and append the event in the appointment transaction. Retain audit history throughout the synthetic-data MVP with no automatic cleanup. |

The session index on `staff_id` supports staff-wide revocation. The audit timeline index orders events by `appointment_id, created_at DESC, id DESC`. Outbox defaults and idempotency uniqueness remain proposals for the notification phase. [Master tables](../../apps/api/migrations/00001_create_master_tables.sql) · [Sessions](../../apps/api/migrations/00002_create_sessions.sql) · [Appointments and audit](../../apps/api/migrations/00003_create_appointments.sql)

**Historical records.** Disable staff and deactivate doctors. Cancel appointments through the state machine and retain their references. Restrict deletion via foreign keys and withhold runtime delete privileges on historical tables, including unreferenced records. The approved patient fields have no active flag. Preserve patient records and leave patient archival semantics open.

## Scheduling constraints and indexes

Require non-null patient, doctor, status and interval endpoints. Enforce `ends_at > starts_at` and `status IN ('booked', 'checked_in', 'completed', 'cancelled')`. Use two separate GiST exclusion constraints on appointments. The expressions below describe each constraint.

| Resource | Equality and overlap operators | Predicate |
| --- | --- | --- |
| Doctor | `doctor_id WITH =, tstzrange(starts_at, ends_at, '[)') WITH &&` | `WHERE (status <> 'cancelled')` |
| Patient | `patient_id WITH =, tstzrange(starts_at, ends_at, '[)') WITH &&` | `WHERE (status <> 'cancelled')` |

Version 3 uses `CREATE EXTENSION IF NOT EXISTS btree_gist` for equality on `BIGINT`. Its DOWN drops the audit and appointment tables and intentionally retains the extension. Other objects in the database may use it. Reapplying UP reuses the installed extension. Touching intervals can coexist. Two non-cancelled visits that overlap for either resource must conflict even with different counterparties. Completed appointments still protect historical intervals. Cancellation releases both resources on commit. [PostgreSQL range constraints](https://www.postgresql.org/docs/18/rangetypes.html#RANGETYPES-CONSTRAINT) · [btree_gist](https://www.postgresql.org/docs/18/btree-gist.html)

Use B-tree indexes on `appointments(starts_at)` for the clinic schedule, `appointments(doctor_id, starts_at)` for a doctor's schedule, and `appointments(patient_id, starts_at)` for a patient's timeline. Reuse the indexes backing primary keys, uniqueness and exclusions. Add the future outbox B-tree on `next_retry_at WHERE status = 'pending'` with its migration.

## State changes and transaction boundaries

| Current status | Allowed operation | Result |
| --- | --- | --- |
| `booked` | Check in, cancel, or reschedule | Set `checked_in_at` on check-in or `cancelled_at` on cancellation. Rescheduling updates the interval on the same row and retains `booked`. |
| `checked_in` | Complete or cancel | Set `completed_at` or `cancelled_at` respectively and preserve `checked_in_at`. |
| `completed`, `cancelled` | None | Reject further transitions and rescheduling. |

**Database row checks.** For booked rows all three lifecycle timestamps are null. Checked-in rows carry only check-in time. Completed rows carry check-in and completion times. Cancelled rows carry cancellation time, no completion time and any prior check-in time. Verify these shapes with explicit null tests. The scheduling command also guards the *previous* status and updates the event time in the same statement. A check on the final row alone cannot enforce the transition graph.

**Booking and doctor deactivation.** At PostgreSQL `READ COMMITTED`, both commands first lock the same doctor row with `SELECT ... FOR UPDATE` and hold the lock until the transaction ends. Booking rechecks that the locked doctor is active, inserts the appointment and its creation event, then commits. After acquiring the doctor lock, deactivation runs a separate statement to check for that doctor's appointments with `status IN ('booked', 'checked_in')`. There is no date filter. Even one past appointment in either state blocks deactivation. Completed and cancelled appointments permit deactivation if no blockers remain. The separate statement sees bookings committed while deactivation was waiting. If the check passes, set the active flag and deactivation time together and commit. [PostgreSQL transaction isolation](https://www.postgresql.org/docs/18/transaction-iso.html)

**Appointment changes.** Lock the appointment row, capture the relevant prior values and update conditionally on the allowed source state. Write its audit event from the actual before and after values in the same transaction. A rejected command, constraint violation or failed audit insert leaves both the appointment and audit history unchanged.

**Rescheduling.** The request supplies the expected original `starts_at` and `ends_at` and the desired new pair. Under the appointment lock, compare both original endpoints as timestamp instants. If either differs from the stored range, return HTTP 409 without writing the row or an audit event. Only a still-`booked` appointment can move. Change only `starts_at` and `ends_at` as business fields, maintain `updated_at`, and append the audit event. Identity, patient, doctor, creator and status are preserved. The two exclusion constraints also apply to the new slot. Changing doctors requires cancellation of the original appointment and a new booking with its own ID and creation event.

**ABA limitation.** If another user moves the appointment from range A to B and then back to A, a request expecting A matches again. It may succeed if the appointment is still booked and the new slot is available. Matching the current range detects a difference in value only. The MVP has no version column, and the audit history still records both intervening moves.

## Authentication, audit and notifications

### Application permission matrix

| Operation | `admin` | `staff` |
| --- | --- | --- |
| Log in and log out | Allow | Allow |
| View doctors | Allow | Allow |
| View, create and update patients | Allow | Allow |
| View, create, reschedule, cancel, check in and complete appointments | Allow | Allow |
| Manage and deactivate doctors | Allow | Deny |
| Manage staff accounts | Allow | Deny |
| View appointment audit logs | Allow | Deny |
| Update or delete appointment audit logs | Deny | Deny |

The Go service must enforce these application permissions for each request. PostgreSQL enforces database privileges for the connection role. Both application roles use the API login `clinicops_app`, whose audit privileges are SELECT and INSERT. Go must therefore restrict audit reads to admins. The separate `clinicops_migrator` login owns the tables and runs migrations.

**Authentication.** Use a per-password random salt and encode the Argon2id cost parameters with the hash. Send the raw session token only in a cookie with `Secure` and `HttpOnly` as in ADR-001. On every authenticated request look up its digest and require `revoked_at IS NULL`, `expires_at > current time` and active staff. Keep passwords, hashes and raw tokens out of audit, payloads and logs.

**Session issuance and staff deactivation.** Both transactions lock the same staff row with `SELECT ... FOR UPDATE` before writing sessions and hold the lock through commit. At issuance, verify login credentials and recheck active status under the lock. Insert the token digest and return the cookie only after commit. Deactivation locks the staff row, sets `is_active = false`, then revokes all sessions for that staff member whose `revoked_at IS NULL`, including expired sessions. Preserve prior revocation timestamps. Run the revocation as a separate statement under `READ COMMITTED` so it sees an issuance committed while waiting for the lock. A failure rolls back both the flag change and the revocations. Reactivation restores account eligibility only. All old sessions remain revoked and a new login is required.

**Session transaction time.** PostgreSQL `now()` and `CURRENT_TIMESTAMP` are fixed at transaction start. A deactivation transaction can start first, wait for an issuance to commit, then observe a session created after its own start time. Using `now()` for revocation in that transaction can violate `sessions_revoked_not_before_created` and roll back the disablement. After acquiring the shared staff lock, sample one fresh instant for issuance and explicitly write `created_at` and `expires_at` exactly eight hours later. For deactivation, take one fresh instant in a separate post-lock statement for all outstanding revocations. Use request-time expiry evaluation for authentication. Test the transaction that starts first acquiring the lock second. [PostgreSQL clock semantics](https://www.postgresql.org/docs/18/functions-datetime.html#FUNCTIONS-DATETIME-CURRENT)

**Append-only audit.** Use a separate migration owner and non-owner API login. Run the migrations as `clinicops_migrator`, which owns the six tables. The non-owner login `clinicops_app` has SELECT, INSERT and UPDATE on the other five tables and only SELECT and INSERT on the audit table. The Go API must authorize audit reads. Remove `UPDATE`, `DELETE` and `TRUNCATE` from the runtime role, inherited roles and `PUBLIC`. The runtime login must lack ownership, superuser, DDL rights on the audit objects, and the ability to assume the owner role. The Compose bootstrap account is unsuitable for normal API traffic. This enforces immutability against the application role. Owners and administrators remain trusted. Build `before_state` and `after_state` from a per-action allowlist. Include only necessary business identifiers, status, appointment timestamps and any other business field explicitly required for that action. A reschedule can record the old and new endpoints, with appointment and actor identified by the audit row's foreign keys. Exclude contact details, patient notes, credentials, session data and full row copies. Keep any required reason in the dedicated field and limit its contents to the action's purpose. [PostgreSQL privileges](https://www.postgresql.org/docs/18/ddl-priv.html)

**Deferred delivery.** Defer the outbox migration, worker, provider integration and LINE account linking until notifications are implemented. Defer `no_show`. When delivery ships, insert the pending outbox row in the same transaction as the appointment and its audit event. Roll back all three on failure. After commit, a worker claims due rows in a short transaction, records a bounded lease and sends outside the business transaction. Recover expired leases and condition completion on ownership of the current lease. A crash between external send and marking the row sent can cause redelivery. Reuse a stable idempotency key on retries and specify provider deduplication limits before enabling a channel. Minimize payload fields to the identifiers and event data required for delivery.

## Independent review findings

The architecture reviewer checked the design against ADR-001 and traced the transactions and privilege boundaries. QA independently examined invalid states, interleaved writes and what an integration test can observe. Both found the six MVP tables and deferred outbox compatible with ADR-001. The table records the design review. The migration review confirmed parent-before-child creation, reverse drop order, six restricted foreign keys, both partial GiST constraints and the three scheduling B-trees. Table ownership depends on the Goose connection identity. Effective privileges also depend on inherited roles, schema access and default grants in the target installation.

| Severity | Evidence and impact | Recommended action |
| --- | --- | --- |
| High | Both booking and deactivation inspect doctor state. A booking can slip between an unlocked check for unresolved visits and the deactivation write. | Use the shared doctor lock and query after acquiring it. Test each command acquiring the lock first on PostgreSQL 18. |
| High | The session predicate checks current staff activity. After reactivation an unexpired, unrevoked token issued before disablement would work again. | Serialize issuance and deactivation on the staff row, revoke all outstanding sessions atomically and require fresh login after reactivation. Exercise both lock orders. |
| High | Atomicity and append-only privileges protect different things. An audit insert can fail after the appointment write, and an owner connection can bypass runtime restrictions. | Verify rollback of the appointment on audit failure and test effective privileges using the actual non-owner role. Withhold runtime `TRUNCATE` as well as `DELETE` on historical tables. |
| Medium | Two reschedules can both observe `booked`. A row lock alone still allows the second writer to overwrite the first writer's slot. | Compare both expected endpoints under lock. Return HTTP 409 for a mismatch and verify the documented ABA limit. |
| Medium | Versions 1 and 3 enforce agreement between doctor activity and deactivation time, and chronological completion/cancellation after check-in. Transaction-start timestamps can still precede an event committed while waiting for a lock. | Sample the event time after locking for the row and its audit. Confirm rules for backdating relative to creation before adding further checks. [PostgreSQL clock semantics](https://www.postgresql.org/docs/18/functions-datetime.html#FUNCTIONS-DATETIME-CURRENT) |
| Medium, deferred | A worker can finish sending after its lease expires. Another attempt using the same worker name may already own the row. | Use a distinct per-claim value in `locked_by` and condition acknowledgement on that claim and a valid lease. Verify recovery and provider deduplication before releasing notifications. |

### Integration checks for implementation

The migration suite checks schema, database constraints, runtime privileges, concurrent exclusions and a simulated appointment/audit transaction. The scenarios below also include acceptance criteria for future Go commands. Use synthetic records and the runtime login in a disposable PostgreSQL 18 database created from the migrations. For lock tests use two independent connections, coordinate when each holds its lock, and inspect committed rows from a fresh transaction. [Migration suite](../../apps/api/tests/migrations/verify.py)

| Exercise | Observable result |
| --- | --- |
| Book partially overlapping, identical and adjacent slots. Vary only the doctor or only the patient, then vary both. Try a zero-length and a reversed interval. | An overlap on either resource fails, including an overlap with a completed visit. Adjacent visits and unrelated resources succeed. Invalid intervals fail. Two concurrent conflicting bookings leave at most one committed appointment and its corresponding event. |
| Cancel a booking while another transaction tries to reuse its slot. Exercise commit and rollback. | Commit releases both the doctor's and the patient's slot. Rollback retains the original appointment, both exclusions and the original audit history. |
| Check past and future booked and checked-in appointments, then a doctor with only terminal appointments. Race booking against deactivation with each side acquiring the doctor lock first. | Either unresolved status blocks deactivation regardless of date. Terminal appointments alone allow it. Booking first leaves a booking and event and prevents deactivation. Deactivation first leaves the doctor inactive and creates neither a booking nor an event. |
| Exercise every allowed transition and reject other transitions, terminal edits, unknown statuses and impossible timestamp shapes. Race check-in against cancellation. | Each success records the real before/after state. Outcomes follow a legal serial order, including check-in followed by cancellation. Rejections leave the row and event count intact. |
| Submit competing reschedules from A to different available slots. Also vary just one expected endpoint, exercise A → B → A, and change doctor by cancellation and new booking. | The first move changes only the slot and update metadata, preserves identity and emits one audit event. A stale range returns HTTP 409 and leaves the winner's slot and event history intact. After A → B → A, expecting A can succeed again. The new booking for another doctor has its own ID and the original remains cancelled. |
| Force an audit insert failure during an otherwise valid change. Exercise audit privileges as the API role in an isolated test database. | The appointment and event both roll back. Legitimate appends succeed. Attempts to update, delete or truncate the log fail. Inspect before/after snapshots for the exact per-action fields and ensure synthetic notes, contact details and token material never appear. |
| Vary email case during staff creation, login and email edits. Repeat patient HN, phone and doctor license values. Attempt orphan references and deletion of referenced records. | Equivalent logins resolve to one account and collide on uniqueness. Duplicate HNs and present licenses fail. Shared phone numbers and multiple absent licenses succeed. Foreign keys preserve valid history. |
| Authenticate with a valid, unknown, expired (including equality at expiry) or revoked token, then repeat for inactive staff. Inspect stored credentials using synthetic input. | Only an unexpired, unrevoked session for active staff succeeds. Storage contains an Argon2id password hash and a session token digest. After reactivation all old tokens remain unusable. A fresh login can establish a new session. |
| Race session issuance against staff deactivation in both lock orders with several existing sessions. Inject a revocation failure in a separate run. | Issuance first yields a session that deactivation then revokes along with all others. Deactivation first prevents issuance. A failed revocation leaves staff activity and every session at their prior values. |
| When notifications ship, roll back a booking, crash after sending, and retry an expired claim. | A rollback leaves no deliverable row. Retries retain their idempotency key. A stale claim cannot acknowledge the newer attempt. |

## Remaining implementation and policy decisions

- Confirm when a null audit actor is legitimate and which business fields each action may record. JSON object checks accept arbitrary keys.
- Implement credential verification, shared locking, allowed transitions, conditional rescheduling, HTTP 409 handling and atomic audit writes. The runtime role can issue a direct row update that bypasses these command protocols. SQL also allows updates to `updated_at` without advancing it.
- **Known limitation before the appointment feature.** Version 3 accepts PostgreSQL's special infinite timestamp values wherever its ordering checks hold. An appointment ending at `infinity` can occupy both schedules indefinitely. Before implementing appointments, introduce a forward migration that checks existing rows for nonfinite values, resolves any found with the owner, and adds and validates `CHECK (isfinite(starts_at) AND isfinite(ends_at))`. Apply equivalent finite checks to populated `checked_in_at`, `completed_at` and `cancelled_at`, preserving their allowed nulls. The no-past-start policy is evaluated at booking or rescheduling time by the service.
- Confirm policies for patient archival, doctor reactivation and backdated lifecycle events.
- At notification implementation, decide event/channel vocabulary, delivery states, lease recovery, idempotency scope and retry policy.
