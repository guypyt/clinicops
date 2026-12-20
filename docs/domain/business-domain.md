# ClinicOps business domain

ClinicOps is an internal browser application for a small, single-branch aesthetic clinic. This document defines the business terms, operating assumptions and scope of the MVP. The workflows below describe the approved target.

## Business context

### BD-01 — Country, language and time

The clinic operates in Thailand. Clinic calendar days begin at midnight in `Asia/Bangkok`. The planned frontend uses Thai as its primary language. Source code and repository documentation use English.

The backend and database represent actual instants. PostgreSQL stores appointment timestamps as `TIMESTAMPTZ`. The calendar must interpret day boundaries in clinic time. The API has no clinic timezone setting today.

### BD-02 — Product and demonstration clinic

**ClinicOps** is the software product. **Luma Aesthetic Clinic** is a fictional business used to demonstrate it with synthetic data. The MVP assumes five staff accounts and one developer. A single clinic needs neither multi-branch operations nor multi-tenancy.

## Current implementation and target scope

| Area | Implemented today | Approved MVP work |
| --- | --- | --- |
| Staff access | Staff authentication and PostgreSQL sessions. The API reports the current role. | Staff Management and backend authorization under [BD-08](#authorization-and-privacy). |
| Scheduling | Tables for patients, doctors, appointments and appointment audit events, including schedule constraints. | Patient and doctor management, a minimal Service Catalog, the calendar, appointment actions and their audit trail. |
| Follow-up | Registered patients have a stable identity in the schema. | CRM Lite reuses that identity for operational contact. |

## People and appointments

### BD-03 — Staff and doctors

Staff members operate the application. A doctor is a schedulable resource with a separate identity and needs no application account in the MVP. The current schema has no doctor-to-staff link. Future doctor sign-in would require a separately designed association.

### BD-04 — Assigned doctor

Every appointment requires exactly one doctor. The database already requires a doctor reference and separately records the staff member who created the appointment. Booking without a doctor or using a placeholder doctor is outside scope.

### BD-05 — Minimal Service Catalog

The future catalog gives each service a stable identity, name, default appointment duration and active or inactive status for new bookings. Deactivating a service preserves historical references. The booked start and end times remain authoritative when a default duration changes.

The catalog and its appointment association have yet to be implemented. Schema, migration, lifecycle and API details remain open.

### BD-06 — One service per appointment

In the target workflow, every appointment covers exactly one service for one registered patient with one assigned doctor. The current appointment schema has no service reference. Staff may book multiple appointments for a patient, including adjacent slots. Each appointment has its own lifecycle. The MVP offers no atomic guarantee across bookings and defers grouping them into a visit.

#### Target appointment workflow

```mermaid
flowchart TD
    P[Find or register patient] --> S[Select one service]
    S --> D[Select doctor and time]
    D --> B[Book appointment]
    B --> I[Check in]
    I --> C[Complete appointment]
    C -. Optional .-> F[Arrange operational follow-up]
    B --> X[Cancel appointment]
    I --> X
```

Only a `booked` appointment can be rescheduled. Moving it retains the patient, doctor, creator and appointment identity. Changing doctors requires cancellation and a new booking. Both `completed` and `cancelled` are terminal states. Each successful appointment change must commit with its audit event. See [state changes and transaction boundaries](../architecture/database-design.md#state-changes-and-transaction-boundaries).

### BD-07 — Scheduling guarantees and limits

PostgreSQL prevents overlapping non-cancelled appointments for either the same doctor or the same patient. A slot can start exactly when the previous slot ends. Cancellation releases both schedules on commit. The [finite timestamp limitation](../architecture/database-design.md#remaining-implementation-and-policy-decisions) requires a forward migration before implementing appointment workflows.

Staff coordinate rooms, equipment and supporting personnel manually. An available appointment slot guarantees none of those resources. Automated room and equipment scheduling is deferred.

## Authorization and privacy

### BD-08 — Staff roles

**Current implementation.** The database constraint on `staff.role` and authentication checks on the Principal accept only `admin` and `staff`. Staff Management and role-based access control are pending.

**Approved target.** Each staff account has one of three static roles. These responsibilities guide least-privilege design. Phase 3.2 must still define and verify permissions for individual endpoints, resources and fields.

| Role | Business responsibilities |
| --- | --- |
| `admin` | Manage staff accounts, doctors and services, oversee clinic operations and access authorized audit records. |
| `receptionist` | Register patients, handle operational contact, book, reschedule and cancel appointments, and manage CRM follow-up. |
| `assistant` | Use the appointment and patient information necessary for check-in and completion, with restricted access to patient contact details. |

The staff entity stays in place. Adopting the target roles requires a forward migration, role assignment for accounts that currently use `staff`, compatible authentication and Principal validation, backend enforcement, and updated fixtures and regression tests.

Relevant role changes must revoke affected sessions. Transactional revocation for role changes and password resets remains future work. The [staff deactivation contract](../architecture/authentication.md#future-staff-management-contract) also requires atomic revocation. Dynamic roles, permission tables and generic policy engines are outside the MVP.

### Data boundaries

Use synthetic data only. The backend must authorize access and return explicit response representations limited to the fields needed for the task. Restrict patient contact details, keep sensitive information out of logs and omit unnecessary medical details from operational notes.

The project excludes real patient data, electronic medical records, diagnosis, clinical treatment records, before-and-after photographs, national identity document storage, medical image processing and financial information. Real-world deployment requires separate privacy, security and regulatory assessment.

## Follow-up and scope limits

### BD-09 — CRM Lite

Patient and customer refer to the same registered person. CRM Lite applies only to registered patients and reuses their identity without a separate customer record. Operational follow-up may include contact history, status and a planned contact date. A follow-up that requires doctor time is a separate appointment. CRM storage and API contracts remain open. Lead management, prospect conversion and sales pipelines are deferred.

### BD-10 — Financial capabilities

The MVP excludes service pricing management, payment collection, billing, receipts, refunds, discounts, promotions, treatment packages, prepaid credits, commission management, accounting and financial reporting. Scheduling and the Service Catalog have no financial responsibilities.

## Target domain relationships

This conceptual model shows business relationships. Staff, session, patient, doctor, appointment and appointment audit already have database tables. Service, its link to appointments and CRM follow-up are future capabilities. The booking workflow requires a creation event for every committed appointment. The staff actor on an audit event is optional.

```mermaid
erDiagram
    STAFF ||--o{ SESSION : owns
    STAFF ||--o{ APPOINTMENT : creates
    DOCTOR ||--o{ APPOINTMENT : attends
    PATIENT ||--o{ APPOINTMENT : has
    APPOINTMENT }o--|| SERVICE : specifies
    APPOINTMENT ||--|{ APPOINTMENT_AUDIT : has
    STAFF o|--o{ APPOINTMENT_AUDIT : performs
    PATIENT ||--o{ CRM_FOLLOWUP : receives
```

## Illustrative operating model

For example, Luma could have one administrator, two receptionists, two clinic assistants, two doctors and three treatment rooms. These counts and artificial durations are illustrative only. They set no production or schema defaults and provide no medical guidance, clinical protocols or treatment recommendations.

| Example service | Duration in minutes |
| --- | ---: |
| Consultation | 15 |
| Botox | 30 |
| Filler | 45 |
| Pico Laser | 45 |
| HIFU | 60 |
| Facial Treatment | 60 |
| Follow-up | 15 |

## Open decisions

- **Access.** Define the endpoint permission matrix, assistant access to individual records and patient contact masking. Staff security design must address legacy role assignment, secure first-administrator bootstrap and session revalidation for critical actions.
- **Scheduling.** Decide how to represent doctor availability, leave and service eligibility, when staff may override default durations, how service deactivation affects upcoming appointments and whether to preserve the service name as booked.
- **Patient contact.** Decide how to detect duplicate patients and define CRM contact and retention policies.

## Related technical documentation

[Architecture overview](../architecture/overview.md) · [Database design](../architecture/database-design.md) · [Authentication architecture](../architecture/authentication.md) · [Testing strategy](../architecture/testing-strategy.md)
