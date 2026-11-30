CREATE TABLE studio.business_browser_csrf (
    csrf_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    browser_hash bytea NOT NULL CHECK (octet_length(browser_hash)=32),
    proof_hash bytea NOT NULL CHECK (octet_length(proof_hash)=32 AND proof_hash<>browser_hash),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at>created_at AND expires_at<=created_at+interval '5 minutes'),
    consumed_by uuid UNIQUE REFERENCES studio.business_browser_flows(intent_id),
    consumed_at timestamptz,
    CHECK ((consumed_by IS NULL)=(consumed_at IS NULL)),
    CHECK (consumed_at>=created_at AND consumed_at<expires_at)
);

CREATE FUNCTION studio.guard_business_browser_csrf() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.consumed_by IS NOT NULL OR NEW.created_at>clock_timestamp()
          OR NEW.expires_at<=clock_timestamp() THEN
            RAISE EXCEPTION 'invalid browser csrf creation';
        END IF;
        RETURN NEW;
    END IF;
    IF ROW(NEW.csrf_id,NEW.station_id,NEW.browser_hash,NEW.proof_hash,NEW.created_at,NEW.expires_at)
      IS DISTINCT FROM ROW(OLD.csrf_id,OLD.station_id,OLD.browser_hash,OLD.proof_hash,OLD.created_at,OLD.expires_at)
      OR OLD.consumed_by IS NOT NULL OR NEW.consumed_by IS NULL OR NEW.expires_at<=clock_timestamp()
      OR NEW.consumed_at<clock_timestamp()-interval '5 seconds' OR NEW.consumed_at>clock_timestamp() THEN
        RAISE EXCEPTION 'invalid browser csrf consumption';
    END IF;
    IF NOT EXISTS(SELECT 1 FROM studio.business_browser_flows f WHERE f.intent_id=NEW.consumed_by
      AND f.station_id=NEW.station_id AND f.status='prepared' AND f.created_at>=NEW.created_at
      AND f.expires_at>clock_timestamp()) THEN
        RAISE EXCEPTION 'invalid browser csrf original flow';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER business_browser_csrf_guard BEFORE INSERT OR UPDATE ON studio.business_browser_csrf
 FOR EACH ROW EXECUTE FUNCTION studio.guard_business_browser_csrf();
CREATE TRIGGER business_browser_csrf_no_delete BEFORE DELETE ON studio.business_browser_csrf
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER business_browser_csrf_no_truncate BEFORE TRUNCATE ON studio.business_browser_csrf
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();
