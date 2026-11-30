-- Forward-only: historical managed connections retain their original facts.
CREATE TABLE studio.desktop_native_preparations (
    preparation_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    environment_ref text NOT NULL CHECK (environment_ref ~ '^[A-Za-z0-9._-]{1,128}$'),
    provider_ref text NOT NULL CHECK (provider_ref ~ '^[A-Za-z0-9._-]{1,128}$'),
    entry_ref text NOT NULL CHECK (entry_ref ~ '^[A-Za-z0-9._-]{1,128}$'),
    entry_config_sha256 text NOT NULL CHECK (entry_config_sha256 ~ '^[0-9a-f]{64}$'),
    host_product_id text NOT NULL CHECK (host_product_id = 'workbuddy'),
    scope_id text NOT NULL CHECK (scope_id = 'workbuddy-b01-v1'),
    device_id text NOT NULL CHECK (device_id ~ '^[A-Za-z0-9_-]{1,128}$'),
    browser_hash text NOT NULL CHECK (browser_hash ~ '^[0-9a-f]{64}$'),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    status text NOT NULL DEFAULT 'prepared' CHECK (status IN ('prepared','authenticated','consumed','cancelled','expired')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    login_intent_id uuid UNIQUE REFERENCES studio.business_browser_flows(intent_id),
    business_session_id uuid,
    subject_id uuid,
    mapping_id uuid,
    mapping_epoch bigint CHECK (mapping_epoch > 0),
    user_revocation_version bigint CHECK (user_revocation_version >= 0),
    directory_revision text CHECK (octet_length(directory_revision) BETWEEN 1 AND 256),
    consumed_by_key uuid,
    connection_id uuid UNIQUE,
    consumed_at timestamptz,
    CHECK (expires_at > created_at AND expires_at <= created_at + interval '5 minutes'),
    CHECK ((business_session_id IS NULL AND subject_id IS NULL AND mapping_id IS NULL AND mapping_epoch IS NULL AND user_revocation_version IS NULL AND directory_revision IS NULL)
        OR (business_session_id IS NOT NULL AND subject_id IS NOT NULL AND mapping_id IS NOT NULL AND mapping_epoch IS NOT NULL AND user_revocation_version IS NOT NULL AND directory_revision IS NOT NULL)),
    CHECK (status NOT IN ('authenticated','consumed') OR business_session_id IS NOT NULL),
    CHECK (status <> 'prepared' OR business_session_id IS NULL),
    CHECK ((status = 'consumed' AND consumed_by_key IS NOT NULL AND connection_id IS NOT NULL AND consumed_at IS NOT NULL AND consumed_at < expires_at)
        OR (status <> 'consumed' AND consumed_by_key IS NULL AND connection_id IS NULL AND consumed_at IS NULL)),
    UNIQUE (station_id,organization_id,subject_id,preparation_id)
);

ALTER TABLE studio.desktop_connections
    ADD COLUMN connection_mode text NOT NULL DEFAULT 'managed_install',
    ADD COLUMN native_preparation_id uuid,
    ALTER COLUMN intent_id DROP NOT NULL,
    ALTER COLUMN release_id DROP NOT NULL,
    ALTER COLUMN manifest_sha256 DROP NOT NULL,
    ADD CONSTRAINT desktop_connection_mode_fields CHECK (
        (connection_mode = 'managed_install' AND intent_id IS NOT NULL AND release_id IS NOT NULL AND manifest_sha256 IS NOT NULL AND native_preparation_id IS NULL)
        OR (connection_mode = 'native_mcp' AND intent_id IS NULL AND release_id IS NULL AND manifest_sha256 IS NULL AND native_preparation_id IS NOT NULL
            AND host_product_id='workbuddy' AND scope_id='workbuddy-b01-v1')),
    ADD CONSTRAINT desktop_connection_native_preparation FOREIGN KEY (station_id,organization_id,subject_id,native_preparation_id)
        REFERENCES studio.desktop_native_preparations(station_id,organization_id,subject_id,preparation_id)
        DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE studio.desktop_native_preparations ADD CONSTRAINT desktop_native_preparation_connection
    FOREIGN KEY (station_id,organization_id,subject_id,connection_id)
    REFERENCES studio.desktop_connections(station_id,organization_id,subject_id,connection_id)
    DEFERRABLE INITIALLY DEFERRED;
CREATE UNIQUE INDEX desktop_connections_active_native_target ON studio.desktop_connections
    (station_id,organization_id,subject_id,environment_ref,host_product_id,scope_id)
    WHERE deleted_at IS NULL AND connection_mode='native_mcp';
CREATE INDEX desktop_native_preparations_expiry ON studio.desktop_native_preparations(expires_at)
    WHERE status IN ('prepared','authenticated');

CREATE FUNCTION studio.guard_desktop_connection_mode() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.connection_mode IS DISTINCT FROM OLD.connection_mode OR NEW.native_preparation_id IS DISTINCT FROM OLD.native_preparation_id THEN
        RAISE EXCEPTION 'immutable desktop connection mode';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_connection_mode_immutable BEFORE UPDATE ON studio.desktop_connections
    FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_connection_mode();

CREATE FUNCTION studio.guard_desktop_native_preparation() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='DELETE' THEN RAISE EXCEPTION 'native preparation history is immutable'; END IF;
    IF ROW(NEW.preparation_id,NEW.station_id,NEW.organization_id,NEW.environment_ref,NEW.provider_ref,NEW.entry_ref,NEW.entry_config_sha256,NEW.host_product_id,NEW.scope_id,NEW.device_id,NEW.browser_hash,NEW.created_at,NEW.expires_at)
       IS DISTINCT FROM ROW(OLD.preparation_id,OLD.station_id,OLD.organization_id,OLD.environment_ref,OLD.provider_ref,OLD.entry_ref,OLD.entry_config_sha256,OLD.host_product_id,OLD.scope_id,OLD.device_id,OLD.browser_hash,OLD.created_at,OLD.expires_at)
       OR NEW.revision <= OLD.revision OR OLD.status IN ('consumed','cancelled','expired')
       OR (OLD.login_intent_id IS NOT NULL AND NEW.login_intent_id IS DISTINCT FROM OLD.login_intent_id)
       OR (OLD.business_session_id IS NOT NULL AND ROW(NEW.business_session_id,NEW.subject_id,NEW.mapping_id,NEW.mapping_epoch,NEW.user_revocation_version,NEW.directory_revision)
            IS DISTINCT FROM ROW(OLD.business_session_id,OLD.subject_id,OLD.mapping_id,OLD.mapping_epoch,OLD.user_revocation_version,OLD.directory_revision))
       OR NOT ((OLD.status='prepared' AND NEW.status IN ('prepared','authenticated','cancelled','expired'))
           OR (OLD.status='authenticated' AND NEW.status IN ('consumed','cancelled','expired')))
       OR (NEW.status IN ('authenticated','consumed') AND NEW.expires_at <= clock_timestamp()) THEN
        RAISE EXCEPTION 'invalid native preparation transition';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_native_preparation_immutable BEFORE UPDATE OR DELETE ON studio.desktop_native_preparations
    FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_native_preparation();

-- The two rows must describe exactly one committed consumption, even if an
-- application accidentally omits its final preparation update in a transaction.
CREATE FUNCTION studio.check_desktop_native_consumption() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE p studio.desktop_native_preparations; c studio.desktop_connections;
BEGIN
    IF TG_TABLE_NAME='desktop_connections' THEN
        IF NEW.connection_mode <> 'native_mcp' THEN RETURN NULL; END IF;
        SELECT * INTO c FROM studio.desktop_connections WHERE connection_id=NEW.connection_id;
        SELECT * INTO p FROM studio.desktop_native_preparations WHERE preparation_id=c.native_preparation_id;
    ELSE
        IF NEW.status <> 'consumed' THEN RETURN NULL; END IF;
        SELECT * INTO p FROM studio.desktop_native_preparations WHERE preparation_id=NEW.preparation_id;
        SELECT * INTO c FROM studio.desktop_connections WHERE connection_id=p.connection_id;
    END IF;
    IF p.preparation_id IS NULL OR c.connection_id IS NULL OR p.status <> 'consumed' OR c.connection_mode <> 'native_mcp'
       OR ROW(c.station_id,c.organization_id,c.subject_id,c.environment_ref,c.host_product_id,c.scope_id,c.device_id,c.native_preparation_id,c.connection_id)
          IS DISTINCT FROM ROW(p.station_id,p.organization_id,p.subject_id,p.environment_ref,p.host_product_id,p.scope_id,p.device_id,p.preparation_id,p.connection_id) THEN
        RAISE EXCEPTION 'native consumption binding mismatch';
    END IF;
    RETURN NULL;
END;
$$;
CREATE CONSTRAINT TRIGGER desktop_connection_native_consumption AFTER INSERT ON studio.desktop_connections
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION studio.check_desktop_native_consumption();
CREATE CONSTRAINT TRIGGER desktop_preparation_native_consumption AFTER INSERT OR UPDATE ON studio.desktop_native_preparations
    DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION studio.check_desktop_native_consumption();
