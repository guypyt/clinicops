INSERT INTO staff(email,password_hash,full_name,role) VALUES
    ('staff1@example.invalid','synthetic-test-hash','Test Staff','staff'),
    ('admin@example.invalid','synthetic-test-hash','Test Admin','admin');
INSERT INTO patients(hn,full_name,phone) VALUES
    ('HN001','Test One','synthetic-shared'),('HN002','Test Two','synthetic-shared');
INSERT INTO patients(hn,full_name) VALUES ('HN003','Test Three');
INSERT INTO doctors(full_name,specialty,license_number) VALUES
    ('Doctor One','General',NULL),('Doctor Two','General',NULL),('Doctor Three','General','TEST-3');
SELECT pg_temp.reject($q$UPDATE staff SET email='Staff1@example.invalid' WHERE id=1$q$,'23514','staff_email_normalized');
SELECT pg_temp.reject($q$UPDATE staff SET email=' staff1@example.invalid ' WHERE id=1$q$,'23514','staff_email_normalized');
SELECT pg_temp.reject($q$UPDATE staff SET email='staff1@example.invalid' WHERE id=2$q$,'23505','staff_email_unique');
SELECT pg_temp.reject($q$UPDATE staff SET password_hash=' ' WHERE id=1$q$,'23514','staff_password_hash_non_empty');
SELECT pg_temp.reject($q$UPDATE staff SET full_name=' Test' WHERE id=1$q$,'23514','staff_full_name_trimmed_non_empty');
SELECT pg_temp.reject($q$UPDATE staff SET role='auditor' WHERE id=1$q$,'23514','staff_role_valid');
SELECT pg_temp.reject($q$UPDATE patients SET hn='hn002' WHERE id=2$q$,'23514','patients_hn_normalized');
SELECT pg_temp.reject($q$UPDATE patients SET hn=' HN002 ' WHERE id=2$q$,'23514','patients_hn_normalized');
SELECT pg_temp.reject($q$UPDATE patients SET hn='HN001' WHERE id=2$q$,'23505','patients_hn_unique');
SELECT pg_temp.reject($q$UPDATE patients SET full_name='' WHERE id=1$q$,'23514','patients_full_name_trimmed_non_empty');
SELECT pg_temp.reject($q$UPDATE patients SET phone=' ' WHERE id=1$q$,'23514','patients_phone_non_empty');
SELECT pg_temp.reject($q$UPDATE patients SET email=' ' WHERE id=1$q$,'23514','patients_email_non_empty');
SELECT pg_temp.reject($q$UPDATE patients SET notes=' ' WHERE id=1$q$,'23514','patients_notes_non_empty');
SELECT pg_temp.reject($q$UPDATE doctors SET full_name=' ' WHERE id=1$q$,'23514','doctors_full_name_trimmed_non_empty');
SELECT pg_temp.reject($q$UPDATE doctors SET specialty='' WHERE id=1$q$,'23514','doctors_specialty_trimmed_non_empty');
SELECT pg_temp.reject('UPDATE doctors SET specialty=NULL WHERE id=1','23502');
SELECT pg_temp.reject($q$UPDATE doctors SET license_number=' L1' WHERE id=1$q$,'23514','doctors_license_number_trimmed_non_empty');
SELECT pg_temp.reject($q$UPDATE doctors SET license_number='TEST-3' WHERE id=1$q$,'23505','doctors_license_number_unique');
SELECT pg_temp.reject($q$UPDATE doctors SET email=' ' WHERE id=1$q$,'23514','doctors_email_non_empty');
SELECT pg_temp.reject($q$UPDATE doctors SET phone=' ' WHERE id=1$q$,'23514','doctors_phone_non_empty');
SELECT pg_temp.reject('UPDATE doctors SET is_active=false WHERE id=3','23514','doctors_active_deactivated_at_consistent');
SELECT pg_temp.reject('UPDATE doctors SET deactivated_at=now() WHERE id=3','23514','doctors_active_deactivated_at_consistent');
UPDATE doctors SET is_active=false,deactivated_at=now() WHERE id=3;
SELECT 'PASS master data, normalization, uniqueness, nullable contacts and license, doctor activity';

INSERT INTO sessions(staff_id,token_hash,created_at,expires_at)
VALUES (1,decode(repeat('11',32),'hex'),'2040-01-01','2040-01-02');
SELECT pg_temp.reject('UPDATE sessions SET staff_id=999','23503','sessions_staff_id_fkey');
SELECT pg_temp.reject($q$UPDATE sessions SET token_hash=decode(repeat('00',31),'hex')$q$,'23514','sessions_token_hash_sha256_len');
SELECT pg_temp.reject($q$UPDATE sessions SET token_hash=decode(repeat('00',33),'hex')$q$,'23514','sessions_token_hash_sha256_len');
SELECT pg_temp.reject('INSERT INTO sessions(staff_id,token_hash,created_at,expires_at) SELECT staff_id,token_hash,created_at,expires_at FROM sessions','23505','sessions_token_hash_unique');
SELECT pg_temp.reject('UPDATE sessions SET expires_at=created_at','23514','sessions_expires_after_created');
SELECT pg_temp.reject($q$UPDATE sessions SET revoked_at=created_at-interval '1 microsecond'$q$,'23514','sessions_revoked_not_before_created');
SELECT pg_temp.reject($q$UPDATE sessions SET user_agent=' '$q$,'23514','sessions_user_agent_non_empty');
UPDATE sessions SET revoked_at=created_at;
SELECT 'PASS session hash length and uniqueness, FK, expiry and revocation bounds';

CREATE FUNCTION pg_temp.book(patient bigint, doctor bigint, t1 timestamptz, t2 timestamptz)
RETURNS bigint LANGUAGE sql AS $$
    INSERT INTO appointments(patient_id,doctor_id,starts_at,ends_at,created_by)
    VALUES (patient,doctor,t1,t2,1) RETURNING id;
$$;
SELECT pg_temp.book(1,1,'2039-01-01 09:00Z','2039-01-01 10:00Z') AS visit \gset
SELECT pg_temp.verify((SELECT status='booked' FROM appointments WHERE id=:visit),'default booked');
SELECT pg_temp.reject($q$SELECT pg_temp.book(2,1,'2039-01-01 09:30Z','2039-01-01 10:30Z')$q$,'23P01','appointments_doctor_no_overlap');
SELECT pg_temp.reject($q$SELECT pg_temp.book(1,2,'2039-01-01 09:30Z','2039-01-01 10:30Z')$q$,'23P01','appointments_patient_no_overlap');
-- The unrelated pair is valid; release its slot so later negative cases
-- each conflict on exactly one resource.
BEGIN;
SELECT pg_temp.book(2,2,'2039-01-01 09:00Z','2039-01-01 10:00Z');
ROLLBACK;
SELECT pg_temp.book(1,1,'2039-01-01 10:00Z','2039-01-01 11:00Z');
SELECT pg_temp.reject('UPDATE appointments SET ends_at=starts_at','23514','appointments_valid_time_range');
SELECT pg_temp.reject($q$UPDATE appointments SET ends_at=starts_at-interval '1 second'$q$,'23514','appointments_valid_time_range');
SELECT pg_temp.reject('UPDATE appointments SET patient_id=999 WHERE id=1','23503','appointments_patient_id_fkey');
SELECT pg_temp.reject('UPDATE appointments SET doctor_id=999 WHERE id=1','23503','appointments_doctor_id_fkey');
SELECT pg_temp.reject('UPDATE appointments SET created_by=999 WHERE id=1','23503','appointments_created_by_fkey');
-- The state and status checks both reject this value. PostgreSQL checks them
-- in name order, so the state constraint reports the failure.
SELECT pg_temp.reject($q$UPDATE appointments SET status='no_show'$q$,'23514','appointments_state_consistent');
SELECT pg_temp.reject($q$UPDATE appointments SET notes=' '$q$,'23514','appointments_notes_non_empty');
SELECT pg_temp.reject($q$UPDATE appointments SET status='checked_in'$q$,'23514','appointments_state_consistent');
SELECT pg_temp.reject($q$UPDATE appointments SET status='cancelled',cancelled_at=starts_at$q$,'23514','appointments_state_consistent');
SELECT pg_temp.reject($q$UPDATE appointments SET checked_in_at=starts_at$q$,'23514','appointments_state_consistent');
UPDATE appointments SET status='checked_in',checked_in_at=starts_at WHERE id=:visit;
SELECT pg_temp.reject($q$UPDATE appointments SET status='completed' WHERE status='checked_in'$q$,'23514','appointments_state_consistent');
SELECT pg_temp.reject($q$UPDATE appointments SET status='completed',completed_at=checked_in_at-interval '1 second' WHERE status='checked_in'$q$,'23514','appointments_completed_not_before_checked_in');
SELECT pg_temp.reject($q$UPDATE appointments SET status='cancelled',cancel_reason='Test',cancelled_at=checked_in_at-interval '1 second' WHERE status='checked_in'$q$,'23514','appointments_cancelled_not_before_checked_in');
SELECT pg_temp.reject($q$UPDATE appointments SET status='cancelled',cancel_reason=' ',cancelled_at=checked_in_at WHERE status='checked_in'$q$,'23514','appointments_cancel_reason_non_empty');
BEGIN;
UPDATE appointments SET status='completed',completed_at=checked_in_at WHERE id=:visit;
SELECT pg_temp.reject($q$SELECT pg_temp.book(2,1,'2039-01-01 09:00Z','2039-01-01 10:00Z')$q$,'23P01','appointments_doctor_no_overlap');
SELECT pg_temp.reject($q$SELECT pg_temp.book(1,2,'2039-01-01 09:00Z','2039-01-01 10:00Z')$q$,'23P01','appointments_patient_no_overlap');
ROLLBACK;
BEGIN;
UPDATE appointments SET status='cancelled',cancel_reason='Synthetic reason',cancelled_at=checked_in_at WHERE id=:visit;
ROLLBACK;
SELECT pg_temp.reject($q$SELECT pg_temp.book(2,1,'2039-01-01 09:00Z','2039-01-01 10:00Z')$q$,'23P01','appointments_doctor_no_overlap');
SELECT pg_temp.reject($q$SELECT pg_temp.book(1,2,'2039-01-01 09:00Z','2039-01-01 10:00Z')$q$,'23P01','appointments_patient_no_overlap');
UPDATE appointments SET status='cancelled',cancel_reason='Synthetic reason',cancelled_at=checked_in_at WHERE id=:visit;
SELECT pg_temp.book(1,1,'2039-01-01 09:00Z','2039-01-01 10:00Z');
SELECT 'PASS appointment states, chronology, independent exclusions, adjacent and released slots';

CREATE FUNCTION pg_temp.audit(visit bigint, action text, prior jsonb, result jsonb)
RETURNS void LANGUAGE sql AS $$
    INSERT INTO appointment_audit_logs(appointment_id,action,before_state,after_state)
    VALUES (visit,action,prior,result);
$$;
SELECT pg_temp.audit(:visit,'created',NULL,'{"status":"booked"}');
SELECT pg_temp.audit(:visit,action,'{}','{}') FROM unnest(ARRAY['rescheduled','checked_in','completed','cancelled']) action;
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'archived',NULL,'{}')$q$,'23514','appointment_audit_logs_action_valid');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'created',NULL,'[]')$q$,'23514','appointment_audit_logs_after_state_json_object');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'checked_in','null','{}')$q$,'23514','appointment_audit_logs_before_state_json_object');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'created','{}','{}')$q$,'23514','appointment_audit_logs_snapshot_consistent');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'completed',NULL,'{}')$q$,'23514','appointment_audit_logs_snapshot_consistent');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(1,'created',NULL,NULL)$q$,'23502');
SELECT pg_temp.reject($q$SELECT pg_temp.audit(999,'created',NULL,'{}')$q$,'23503','appointment_audit_logs_appointment_id_fkey');
SELECT pg_temp.reject($q$INSERT INTO appointment_audit_logs(appointment_id,actor_staff_id,action,after_state) VALUES(1,999,'created','{}')$q$,'23503','appointment_audit_logs_actor_staff_id_fkey');
SELECT pg_temp.reject($q$INSERT INTO appointment_audit_logs(appointment_id,action,after_state,reason) VALUES(1,'created','{}',' ')$q$,'23514','appointment_audit_logs_reason_non_empty');
SELECT pg_temp.reject('UPDATE appointment_audit_logs SET reason=NULL','42501');
SELECT pg_temp.reject('DELETE FROM appointment_audit_logs','42501');
SELECT pg_temp.reject('TRUNCATE appointment_audit_logs','42501');
SELECT pg_temp.verify((SELECT count(*) FROM appointment_audit_logs)=5,'audit SELECT/INSERT');
SELECT 'PASS runtime audit reads/appends, denied mutation, audit actions and JSON shape';

-- Simulate the writer under the real app login. An audit failure aborts the
-- transaction containing the already successful appointment INSERT.
BEGIN;
SELECT pg_temp.book(1,1,'2041-01-01','2041-01-02') AS rolled_back_id \gset
\set ON_ERROR_STOP off
SELECT pg_temp.audit(:rolled_back_id,'created',NULL,'[]');
\set audit_error :SQLSTATE
\set ON_ERROR_STOP on
ROLLBACK;
SELECT pg_temp.verify(:'audit_error'='23514'
    AND NOT EXISTS(SELECT FROM appointments WHERE id=:rolled_back_id)
    AND NOT EXISTS(SELECT FROM appointment_audit_logs WHERE appointment_id=:rolled_back_id),
    'failed audit rolls back both records');
BEGIN;
SELECT pg_temp.book(1,1,'2041-01-01','2041-01-02') AS committed_id \gset
SELECT pg_temp.audit(:committed_id,'created',NULL,'{"status":"booked"}');
COMMIT;
SELECT pg_temp.verify((SELECT count(*) FROM appointments a JOIN appointment_audit_logs l
    ON l.appointment_id=a.id WHERE a.id=:committed_id AND l.action='created'
    AND l.before_state IS NULL AND l.after_state=jsonb_build_object('status',a.status))=1,
    'appointment and matching audit snapshot commit');
SELECT 'PASS simulated appointment and audit transaction commit and rollback';
