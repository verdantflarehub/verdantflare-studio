CREATE TABLE studio.desktop_artifact_uploads (
    registration_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    subject_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    mapping_id uuid NOT NULL,
    mapping_epoch bigint NOT NULL CHECK (mapping_epoch > 0),
    target_kind text NOT NULL CHECK (target_kind = 'project'),
    target_id uuid NOT NULL,
    target_revision_id uuid NOT NULL,
    write_id uuid NOT NULL,
    sha256 text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size bigint NOT NULL CHECK (size >= 0 AND size <= 1073741824),
    upload_id uuid,
    store_id uuid,
    artifact_id uuid,
    version_id uuid,
    state text NOT NULL DEFAULT 'preparing'
        CHECK (state IN ('preparing','prepared','uploading','completed','expired','failed')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision > 0),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    expires_at timestamptz NOT NULL,
    UNIQUE (organization_id,subject_id,target_kind,target_id,write_id),
    UNIQUE (organization_id,subject_id,write_id),
    UNIQUE (organization_id,upload_id),
    UNIQUE (organization_id,store_id,artifact_id,version_id),
    FOREIGN KEY (station_id,organization_id,subject_id,connection_id)
        REFERENCES studio.desktop_connections(station_id,organization_id,subject_id,connection_id),
    CHECK (expires_at = created_at + interval '24 hours'),
    CHECK (updated_at >= created_at),
    CHECK ((upload_id IS NULL AND store_id IS NULL AND artifact_id IS NULL AND version_id IS NULL)
        OR (upload_id IS NOT NULL AND store_id IS NOT NULL AND artifact_id IS NOT NULL AND version_id IS NOT NULL)),
    CHECK (state NOT IN ('prepared','uploading','completed') OR upload_id IS NOT NULL),
    CHECK (state <> 'preparing' OR upload_id IS NULL)
);
CREATE INDEX desktop_artifact_uploads_expiry ON studio.desktop_artifact_uploads(expires_at,registration_id)
    WHERE state IN ('preparing','prepared','uploading');
CREATE INDEX desktop_artifact_uploads_terminal ON studio.desktop_artifact_uploads(updated_at,registration_id)
    WHERE state IN ('completed','expired','failed');

-- The key hashes a canonical tuple of random UUIDs, not a credential or URL.
CREATE FUNCTION studio.desktop_upload_key(org uuid, subject uuid, write_key uuid)
RETURNS text LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT encode(sha256(convert_to(org::text || ':' || subject::text || ':' || write_key::text,'UTF8')),'hex');
$$;
CREATE FUNCTION studio.desktop_upload_target(kind text, target uuid, target_revision uuid)
RETURNS text LANGUAGE sql IMMUTABLE STRICT AS $$
    SELECT encode(sha256(convert_to(kind || ':' || target::text || ':' || target_revision::text,'UTF8')),'hex');
$$;
CREATE TABLE studio.desktop_artifact_upload_tombstones (
    key_sha256 text PRIMARY KEY CHECK (key_sha256 ~ '^[0-9a-f]{64}$'),
    target_sha256 text NOT NULL CHECK (target_sha256 ~ '^[0-9a-f]{64}$'),
    state text NOT NULL CHECK (state IN ('completed','expired','failed')),
    retained_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE FUNCTION studio.guard_desktop_artifact_upload() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'TRUNCATE' THEN
        RAISE EXCEPTION 'desktop upload facts are retained';
    END IF;
    IF TG_OP = 'DELETE' THEN
        IF OLD.state NOT IN ('completed','expired','failed')
           OR OLD.updated_at > clock_timestamp() - interval '90 days'
           OR NOT EXISTS (
             SELECT 1 FROM studio.desktop_artifact_upload_tombstones t
             WHERE t.key_sha256=studio.desktop_upload_key(OLD.organization_id,OLD.subject_id,OLD.write_id)
               AND t.target_sha256=studio.desktop_upload_target(OLD.target_kind,OLD.target_id,OLD.target_revision_id)
               AND t.state=OLD.state) THEN
            RAISE EXCEPTION 'desktop upload deletion requires retained tombstone';
        END IF;
        RETURN OLD;
    END IF;
    IF TG_OP = 'INSERT' THEN
        IF EXISTS (SELECT 1 FROM studio.desktop_artifact_upload_tombstones t
          WHERE t.key_sha256=studio.desktop_upload_key(NEW.organization_id,NEW.subject_id,NEW.write_id)) THEN
            RAISE EXCEPTION 'desktop upload key retired';
        END IF;
        RETURN NEW;
    END IF;
    IF (to_jsonb(NEW)-'upload_id'-'store_id'-'artifact_id'-'version_id'-'state'-'revision'-'updated_at')
       IS DISTINCT FROM (to_jsonb(OLD)-'upload_id'-'store_id'-'artifact_id'-'version_id'-'state'-'revision'-'updated_at')
       OR OLD.state IN ('completed','expired','failed')
       OR NEW.revision <> OLD.revision+1
       OR NEW.updated_at < OLD.updated_at
       OR (OLD.upload_id IS NOT NULL AND
          (NEW.upload_id,NEW.store_id,NEW.artifact_id,NEW.version_id) IS DISTINCT FROM
          (OLD.upload_id,OLD.store_id,OLD.artifact_id,OLD.version_id))
       OR NOT ((OLD.state='preparing' AND NEW.state IN ('prepared','expired','failed'))
           OR (OLD.state='prepared' AND NEW.state IN ('uploading','expired','failed'))
           OR (OLD.state='uploading' AND NEW.state IN ('uploading','completed','expired','failed')))
       OR (NEW.state='expired' AND NEW.expires_at>clock_timestamp()) THEN
        RAISE EXCEPTION 'invalid desktop upload transition';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER desktop_artifact_upload_guard BEFORE INSERT OR UPDATE OR DELETE ON studio.desktop_artifact_uploads
    FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_artifact_upload();
CREATE TRIGGER desktop_artifact_upload_no_truncate BEFORE TRUNCATE ON studio.desktop_artifact_uploads
    FOR EACH STATEMENT EXECUTE FUNCTION studio.guard_desktop_artifact_upload();
CREATE FUNCTION studio.guard_desktop_upload_tombstone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'desktop upload tombstones are retained';
END;
$$;
CREATE TRIGGER desktop_upload_tombstones_retained BEFORE UPDATE OR DELETE ON studio.desktop_artifact_upload_tombstones
    FOR EACH ROW EXECUTE FUNCTION studio.guard_desktop_upload_tombstone();
CREATE TRIGGER desktop_upload_tombstones_no_truncate BEFORE TRUNCATE ON studio.desktop_artifact_upload_tombstones
    FOR EACH STATEMENT EXECUTE FUNCTION studio.guard_desktop_upload_tombstone();
