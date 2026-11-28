CREATE FUNCTION pg_temp.verify(ok boolean, label text) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    IF ok IS DISTINCT FROM true THEN
        RAISE EXCEPTION 'Verification failed: %', label;
    END IF;
END $$;

-- Each failing statement runs inside a subtransaction. An unexpected success,
-- SQLSTATE or constraint name aborts the verification session.
CREATE FUNCTION pg_temp.reject(command text, expected_state text, expected_name text DEFAULT NULL)
RETURNS void LANGUAGE plpgsql AS $$
DECLARE
    actual_name text;
BEGIN
    BEGIN
        EXECUTE command;
    EXCEPTION WHEN OTHERS THEN
        GET STACKED DIAGNOSTICS actual_name = CONSTRAINT_NAME;
        IF SQLSTATE <> expected_state OR
           (expected_name IS NOT NULL AND actual_name IS DISTINCT FROM expected_name) THEN
            RAISE EXCEPTION 'Expected %/%, received %/% for %',
                expected_state, expected_name, SQLSTATE, actual_name, command;
        END IF;
        RETURN;
    END;
    RAISE EXCEPTION 'Unexpected success for %', command;
END $$;
