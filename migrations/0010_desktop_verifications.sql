CREATE TABLE studio.desktop_verifications (
    verification_id uuid PRIMARY KEY,
    connection_id uuid NOT NULL REFERENCES studio.desktop_connections(connection_id),
    connection_revision bigint NOT NULL CHECK (connection_revision > 0),
    authorization_epoch bigint NOT NULL CHECK (authorization_epoch > 0),
    context_sha256 text NOT NULL CHECK (context_sha256 ~ '^[0-9a-f]{64}$'),
    identity_sha256 text NOT NULL CHECK (identity_sha256 ~ '^[0-9a-f]{64}$'),
    capabilities_sha256 text NOT NULL CHECK (capabilities_sha256 ~ '^[0-9a-f]{64}$'),
    config_sha256 text NOT NULL CHECK (config_sha256 ~ '^[0-9a-f]{64}$'),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','collecting','expired','invalidated')),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL,
    invalidated_at timestamptz,
    CHECK (expires_at = created_at + interval '10 minutes'),
    CHECK ((status = 'invalidated') = (invalidated_at IS NOT NULL))
);
CREATE INDEX desktop_verifications_connection ON studio.desktop_verifications(connection_id,verification_id);

CREATE FUNCTION studio.guard_desktop_verification() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP <> 'UPDATE' THEN
        RAISE EXCEPTION 'desktop verification facts are retained';
    END IF;
    IF (to_jsonb(NEW) - 'status' - 'invalidated_at') IS DISTINCT FROM
       (to_jsonb(OLD) - 'status' - 'invalidated_at')
       OR OLD.status IN ('expired','invalidated')
       OR (OLD.status = 'collecting' AND NEW.status = 'pending') THEN
        RAISE EXCEPTION 'invalid desktop verification transition';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_verifications_binding BEFORE UPDATE OR DELETE ON studio.desktop_verifications
 FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_verification();
CREATE TRIGGER desktop_verifications_retained BEFORE TRUNCATE ON studio.desktop_verifications
 FOR EACH STATEMENT EXECUTE FUNCTION studio.guard_desktop_verification();

CREATE FUNCTION studio.invalidate_desktop_verifications() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.revision IS DISTINCT FROM OLD.revision
       OR NEW.authorization_epoch IS DISTINCT FROM OLD.authorization_epoch
       OR NEW.config_sha256 IS DISTINCT FROM OLD.config_sha256
       OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at THEN
        UPDATE studio.desktop_verifications SET status='invalidated',invalidated_at=clock_timestamp()
        WHERE connection_id=NEW.connection_id AND status IN ('pending','collecting');
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_connection_invalidates_verifications AFTER UPDATE ON studio.desktop_connections
 FOR EACH ROW EXECUTE FUNCTION studio.invalidate_desktop_verifications();

CREATE TABLE studio.desktop_observations (
    verification_id uuid NOT NULL REFERENCES studio.desktop_verifications(verification_id),
    observation_id uuid NOT NULL,
    kind text NOT NULL CHECK (kind IN ('installed','loaded','connected','capabilities_ready')),
    evidence_ref jsonb NOT NULL CHECK (
        jsonb_typeof(evidence_ref)='object'
        AND evidence_ref ?& ARRAY['store_id','artifact_id','version_id']
        AND (evidence_ref - 'store_id' - 'artifact_id' - 'version_id')='{}'::jsonb
        AND jsonb_typeof(evidence_ref->'store_id')='string'
        AND jsonb_typeof(evidence_ref->'artifact_id')='string'
        AND jsonb_typeof(evidence_ref->'version_id')='string'
        AND evidence_ref->>'store_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$'
        AND evidence_ref->>'artifact_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$'
        AND evidence_ref->>'version_id' ~ '^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$'
    ),
    evidence_sha256 text NOT NULL CHECK (evidence_sha256 ~ '^[0-9a-f]{64}$'),
    request_sha256 text NOT NULL CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
    source text NOT NULL CHECK (source = 'local_reported'),
    adapter_version text NOT NULL CHECK (adapter_version ~ '^[A-Za-z0-9._-]{1,128}$'),
    received_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (verification_id,observation_id)
);
CREATE FUNCTION studio.guard_desktop_observation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'desktop observation facts are retained';
END;
$$;
CREATE TRIGGER desktop_observations_retained BEFORE UPDATE OR DELETE ON studio.desktop_observations
 FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_observation();
CREATE TRIGGER desktop_observations_no_truncate BEFORE TRUNCATE ON studio.desktop_observations
 FOR EACH STATEMENT EXECUTE FUNCTION studio.guard_desktop_observation();
