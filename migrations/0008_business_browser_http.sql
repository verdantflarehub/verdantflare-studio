CREATE TABLE studio.business_browser_flow_targets (
    intent_id uuid PRIMARY KEY REFERENCES studio.business_browser_flows(intent_id),
    station_id uuid NOT NULL,
    target_ref text NOT NULL CHECK (length(target_ref) BETWEEN 1 AND 256 AND target_ref !~ '[[:space:][:cntrl:]]')
);
CREATE FUNCTION studio.guard_business_browser_flow_target() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS(SELECT 1 FROM studio.business_browser_flows f WHERE f.intent_id=NEW.intent_id
      AND f.station_id=NEW.station_id AND f.status='prepared' AND f.expires_at>clock_timestamp()) THEN
        RAISE EXCEPTION 'invalid browser original target';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER business_browser_flow_target_insert BEFORE INSERT ON studio.business_browser_flow_targets
 FOR EACH ROW EXECUTE FUNCTION studio.guard_business_browser_flow_target();
CREATE TRIGGER business_browser_flow_targets_immutable BEFORE UPDATE OR DELETE ON studio.business_browser_flow_targets
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER business_browser_flow_targets_no_truncate BEFORE TRUNCATE ON studio.business_browser_flow_targets
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();

CREATE TABLE studio.business_browser_rate_buckets (
    station_id uuid NOT NULL,
    bucket_key text NOT NULL CHECK (bucket_key='station' OR bucket_key ~ '^source:[0-9a-f]{64}$'),
    available double precision NOT NULL CHECK (available>=0 AND available<=600),
    updated_at timestamptz NOT NULL,
    PRIMARY KEY(station_id,bucket_key),
    CHECK (bucket_key='station' OR available<=60)
);

CREATE TABLE studio.business_browser_flow_registrations (
    intent_id uuid PRIMARY KEY REFERENCES studio.business_browser_flows(intent_id),
    station_id uuid NOT NULL,
    attempted_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
-- Existing evidence cannot prove that a pre-upgrade non-prepared flow never
-- attempted Core I/O. Retain the conservative cleanup requirement.
INSERT INTO studio.business_browser_flow_registrations(intent_id,station_id)
 SELECT intent_id,station_id FROM studio.business_browser_flows WHERE status<>'prepared';
CREATE TRIGGER business_browser_flow_registration_insert BEFORE INSERT ON studio.business_browser_flow_registrations
 FOR EACH ROW EXECUTE FUNCTION studio.guard_business_browser_flow_target();
CREATE TRIGGER business_browser_flow_registrations_immutable BEFORE UPDATE OR DELETE ON studio.business_browser_flow_registrations
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER business_browser_flow_registrations_no_truncate BEFORE TRUNCATE ON studio.business_browser_flow_registrations
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();
