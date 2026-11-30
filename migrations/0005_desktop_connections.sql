CREATE TABLE studio.desktop_connections (
    connection_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    device_id text NOT NULL CHECK (device_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    host_product_id text NOT NULL CHECK (host_product_id IN ('codex','claude','antigravity','workbuddy','deepseek')),
    scope_id text NOT NULL CHECK (scope_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    environment_ref text NOT NULL CHECK (environment_ref ~ '^[A-Za-z0-9._-]{1,128}$'),
    intent_id uuid NOT NULL,
    release_id text NOT NULL CHECK (octet_length(release_id) BETWEEN 1 AND 128),
    manifest_sha256 text NOT NULL CHECK (manifest_sha256 ~ '^[0-9a-f]{64}$'),
    config_sha256 text CHECK (config_sha256 ~ '^[0-9a-f]{64}$'),
    label text NOT NULL CHECK (octet_length(label) <= 128),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    authorization_epoch bigint NOT NULL DEFAULT 1 CHECK (authorization_epoch > 0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    deleted_at timestamptz,
    UNIQUE (station_id,organization_id,subject_id,connection_id)
);
CREATE UNIQUE INDEX desktop_connections_active_target ON studio.desktop_connections
 (station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref)
 WHERE deleted_at IS NULL;
CREATE INDEX desktop_connections_owner ON studio.desktop_connections
 (station_id,organization_id,subject_id,environment_ref,connection_id);

CREATE FUNCTION studio.guard_desktop_connection() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.connection_id IS DISTINCT FROM OLD.connection_id
       OR NEW.station_id IS DISTINCT FROM OLD.station_id
       OR NEW.organization_id IS DISTINCT FROM OLD.organization_id
       OR NEW.subject_id IS DISTINCT FROM OLD.subject_id
       OR NEW.device_id IS DISTINCT FROM OLD.device_id
       OR NEW.host_product_id IS DISTINCT FROM OLD.host_product_id
       OR NEW.scope_id IS DISTINCT FROM OLD.scope_id
       OR NEW.environment_ref IS DISTINCT FROM OLD.environment_ref
       OR NEW.created_at IS DISTINCT FROM OLD.created_at
       OR NEW.revision <= OLD.revision
       OR NEW.authorization_epoch < OLD.authorization_epoch
       OR (OLD.deleted_at IS NOT NULL)
       OR (NEW.deleted_at IS NOT NULL AND NEW.authorization_epoch <= OLD.authorization_epoch) THEN
        RAISE EXCEPTION 'invalid desktop connection transition';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_connection_immutable_binding BEFORE UPDATE ON studio.desktop_connections
 FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_connection();

CREATE TABLE studio.desktop_idempotency (
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    environment_ref text NOT NULL,
    idempotency_key uuid NOT NULL,
    request_sha256 text NOT NULL CHECK (request_sha256 ~ '^[0-9a-f]{64}$'),
    connection_id uuid NOT NULL REFERENCES studio.desktop_connections(connection_id),
    response jsonb NOT NULL CHECK (jsonb_typeof(response)='object'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL DEFAULT clock_timestamp()+interval '24 hours',
    PRIMARY KEY (station_id,organization_id,subject_id,environment_ref,idempotency_key),
    FOREIGN KEY (station_id,organization_id,subject_id,connection_id)
      REFERENCES studio.desktop_connections(station_id,organization_id,subject_id,connection_id)
);
CREATE TABLE studio.desktop_credential_outbox (
    operation_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    connection_revision bigint NOT NULL CHECK (connection_revision>0),
    authorization_epoch bigint NOT NULL CHECK (authorization_epoch>0),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','applied','retrying')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    checked_at timestamptz,
    receipt_sha256 text CHECK (receipt_sha256 ~ '^[0-9a-f]{64}$'),
    UNIQUE (station_id,connection_id,authorization_epoch),
    FOREIGN KEY (station_id,organization_id,subject_id,connection_id)
      REFERENCES studio.desktop_connections(station_id,organization_id,subject_id,connection_id)
);
