BEGIN;

CREATE ROLE kosm_apps NOLOGIN;
CREATE SCHEMA kosm;
REVOKE ALL ON SCHEMA kosm FROM PUBLIC;

CREATE FUNCTION kosm.reconcile_role(binding text, verifier text)
RETURNS boolean
LANGUAGE plpgsql SECURITY DEFINER SET search_path = pg_catalog, pg_temp AS $$
DECLARE
    principal text := 'kosm_' || binding;
    existing oid;
    database_owner oid;
BEGIN
    IF binding IS NULL OR binding !~ '^[a-f0-9]{32}$' OR verifier IS NULL THEN
        RAISE EXCEPTION 'Invalid binding';
    END IF;

    PERFORM pg_advisory_xact_lock(hashtextextended(principal, 0));
    SELECT oid INTO existing FROM pg_roles WHERE rolname = principal;
    SELECT datdba INTO database_owner FROM pg_database WHERE datname = principal;
    IF existing IS NOT NULL AND NOT pg_has_role(existing, 'kosm_apps', 'MEMBER') THEN
        RAISE EXCEPTION 'Unmanaged role';
    END IF;
    IF database_owner IS NOT NULL AND database_owner IS DISTINCT FROM existing THEN
        RAISE EXCEPTION 'Unmanaged database';
    END IF;

    IF verifier = 'retain' THEN
        IF existing IS NOT NULL THEN
            EXECUTE format('ALTER ROLE %I NOLOGIN PASSWORD NULL', principal);
        END IF;
        RETURN true;
    END IF;

    IF verifier = '' THEN
        IF database_owner IS NOT NULL THEN
            RETURN false;
        END IF;
        IF existing IS NOT NULL THEN
            EXECUTE format('DROP ROLE %I', principal);
        END IF;
        RETURN true;
    END IF;

    IF verifier !~ '^SCRAM-SHA-256\$4096:[A-Za-z0-9+/]{22}==\$[A-Za-z0-9+/]{43}=:[A-Za-z0-9+/]{43}=$' THEN
        RAISE EXCEPTION 'Invalid verifier';
    END IF;
    IF existing IS NULL THEN
        EXECUTE format('CREATE ROLE %I NOLOGIN NOINHERIT', principal);
        EXECUTE format('GRANT kosm_apps TO %I WITH SET FALSE', principal);
    END IF;
    IF database_owner IS NULL THEN
        RETURN false;
    END IF;

    EXECUTE format('REVOKE ALL ON DATABASE %I FROM PUBLIC', principal);
    EXECUTE format('ALTER ROLE %I LOGIN PASSWORD %L', principal, verifier);
    RETURN true;
END;
$$;

REVOKE ALL ON FUNCTION kosm.reconcile_role(text, text) FROM PUBLIC;
GRANT USAGE ON SCHEMA kosm TO kosm_provisioner;
GRANT EXECUTE ON FUNCTION kosm.reconcile_role(text, text) TO kosm_provisioner;

COMMIT;
