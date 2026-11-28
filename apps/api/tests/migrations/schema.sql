-- Catalog checks run after each UP, using the effective privileges of the API login.
SELECT pg_temp.verify(
    (SELECT array_agg(tablename::text ORDER BY tablename)
       FROM pg_tables WHERE schemaname='public' AND tablename <> 'goose_db_version')
    = ARRAY['appointment_audit_logs','appointments','doctors','patients','sessions','staff'],
    'exactly the six business tables');
SELECT pg_temp.verify(EXISTS (SELECT FROM pg_extension WHERE extname='btree_gist'), 'btree_gist');
SELECT pg_temp.verify(current_user='clinicops_app'
    AND NOT pg_has_role(current_user,'clinicops_migrator','MEMBER')
    AND NOT has_schema_privilege('public','CREATE')
    AND NOT has_database_privilege(current_database(),'CREATE')
    AND (SELECT NOT (rolsuper OR rolcreaterole OR rolcreatedb) FROM pg_roles WHERE rolname=current_user),
    'unprivileged runtime role');

WITH expected(tbl, nullable) AS (VALUES
    ('staff',''), ('patients','date_of_birth,email,notes,phone'),
    ('doctors','deactivated_at,email,license_number,phone'),
    ('sessions','ip_address,revoked_at,user_agent'),
    ('appointments','cancel_reason,cancelled_at,checked_in_at,completed_at,notes'),
    ('appointment_audit_logs','actor_staff_id,before_state,reason'))
SELECT pg_temp.verify(c.relowner='clinicops_migrator'::regrole AND
    (SELECT count(*) FROM pg_attribute WHERE attrelid=c.oid AND attname='id'
        AND attidentity='a' AND atttypid='bigint'::regtype)=1 AND
    (SELECT count(*) FROM pg_constraint WHERE conrelid=c.oid AND contype='p'
        AND pg_get_constraintdef(oid)='PRIMARY KEY (id)')=1 AND
    (SELECT coalesce(string_agg(attname,',' ORDER BY attname),'') FROM pg_attribute
        WHERE attrelid=c.oid AND attnum>0 AND NOT attisdropped AND NOT attnotnull)=nullable,
    tbl || ' ownership, identity PK and nullability')
FROM expected JOIN pg_class c ON c.oid=tbl::regclass;

SELECT pg_temp.verify(has_table_privilege(current_user, c.oid, p.priv)
    = (p.priv IN ('SELECT','INSERT') OR (p.priv='UPDATE' AND c.relname<>'appointment_audit_logs')),
    c.relname || ' ' || p.priv)
FROM pg_class c CROSS JOIN unnest(ARRAY['SELECT','INSERT','UPDATE','DELETE','TRUNCATE','REFERENCES','TRIGGER','MAINTAIN']) p(priv)
WHERE c.relnamespace='public'::regnamespace AND c.relkind='r' AND c.relname<>'goose_db_version';

SELECT pg_temp.verify(
    NOT has_any_column_privilege('appointment_audit_logs', 'UPDATE')
    AND NOT has_any_column_privilege('appointment_audit_logs', 'INSERT WITH GRANT OPTION')
    AND NOT has_any_column_privilege('appointment_audit_logs', 'SELECT WITH GRANT OPTION')
    AND NOT has_any_column_privilege('goose_db_version', 'INSERT, UPDATE')
    AND NOT has_table_privilege('goose_db_version', 'DELETE, TRUNCATE'),
    'runtime cannot update audit columns, delegate audit access or write migration history');

WITH expected(tbl,col,parent) AS (VALUES
    ('appointments','patient_id','patients'), ('appointments','doctor_id','doctors'),
    ('appointments','created_by','staff'), ('sessions','staff_id','staff'),
    ('appointment_audit_logs','appointment_id','appointments'),
    ('appointment_audit_logs','actor_staff_id','staff'))
SELECT pg_temp.verify(EXISTS (SELECT FROM pg_constraint c
    WHERE c.conrelid=tbl::regclass AND c.confrelid=parent::regclass AND c.contype='f'
      AND c.confdeltype='r' AND c.convalidated
      AND pg_get_constraintdef(c.oid)=format('FOREIGN KEY (%s) REFERENCES %s(id) ON DELETE RESTRICT',col,parent)),
    tbl || '.' || col || ' foreign key') FROM expected;

WITH expected(tbl,cols) AS (VALUES
    ('sessions','staff_id'), ('appointments','starts_at'),
    ('appointments','doctor_id, starts_at'), ('appointments','patient_id, starts_at'),
    ('appointment_audit_logs','appointment_id, created_at DESC, id DESC'))
SELECT pg_temp.verify(EXISTS (SELECT FROM pg_indexes WHERE schemaname='public' AND tablename=tbl
    AND indexdef LIKE '% USING btree (' || cols || ')'),tbl || ' index on ' || cols) FROM expected;
SELECT pg_temp.verify((SELECT count(*) FROM pg_constraint
    WHERE conrelid='appointments'::regclass AND contype='x' AND convalidated
    AND conname IN ('appointments_doctor_no_overlap','appointments_patient_no_overlap'))=2,
    'two independent exclusion constraints');

-- The row-shape check can reject an unknown status before this check runs.
SELECT pg_temp.verify(EXISTS (SELECT FROM pg_constraint
    WHERE conrelid='appointments'::regclass AND contype='c' AND convalidated
    AND conname='appointments_status_valid'), 'explicit appointment status check');
