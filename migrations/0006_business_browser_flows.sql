CREATE TABLE studio.business_browser_flows (
    intent_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    provider_ref text NOT NULL CHECK (provider_ref ~ '^[A-Za-z0-9._-]{1,128}$'),
    context_sha256 text NOT NULL CHECK (context_sha256 ~ '^[0-9a-f]{64}$'),
    browser_hash bytea NOT NULL CHECK (octet_length(browser_hash)=32),
    state_hash bytea NOT NULL CHECK (octet_length(state_hash)=32 AND state_hash<>browser_hash),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at>created_at AND expires_at<=created_at+interval '5 minutes'),
    status text NOT NULL DEFAULT 'prepared' CHECK (status IN
      ('prepared','registered','exchanging','cookie_pending','completed','cancelled','expired','restart_required')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
    request_ref text CHECK (length(request_ref) BETWEEN 1 AND 256 AND request_ref !~ '[[:space:][:cntrl:]]'),
    request_expires_at timestamptz,
    handoff_hash bytea CHECK (octet_length(handoff_hash)=32),
    lease_id uuid,
    lease_expires_at timestamptz,
    attempted_at timestamptz,
    recover_after timestamptz,
    session_id uuid,
    session_expires_at timestamptz,
    CHECK ((request_ref IS NULL)=(request_expires_at IS NULL)),
    CHECK (request_expires_at>created_at AND request_expires_at<=expires_at),
    CHECK ((lease_id IS NULL)=(lease_expires_at IS NULL)),
    CHECK ((status='exchanging')=(lease_id IS NOT NULL)),
    CHECK (lease_expires_at>attempted_at AND lease_expires_at<=attempted_at+interval '4 seconds'),
    CHECK ((attempted_at IS NULL)=(recover_after IS NULL)),
    CHECK (recover_after=attempted_at+interval '65 seconds'),
    CHECK ((session_id IS NULL)=(session_expires_at IS NULL)),
    CHECK (session_expires_at>created_at AND session_expires_at<=created_at+interval '8 hours 5 minutes'),
    CHECK (status NOT IN ('registered','exchanging','cookie_pending') OR request_ref IS NOT NULL),
    CHECK (status NOT IN ('exchanging','cookie_pending','completed','restart_required') OR handoff_hash IS NOT NULL),
    CHECK (status NOT IN ('cookie_pending','completed') OR session_id IS NOT NULL),
    CHECK (status NOT IN ('completed','cancelled','expired','restart_required') OR request_ref IS NULL)
);

CREATE FUNCTION studio.guard_business_browser_flow() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF ROW(NEW.intent_id,NEW.station_id,NEW.organization_id,NEW.provider_ref,NEW.context_sha256,
      NEW.browser_hash,NEW.state_hash,NEW.created_at,NEW.expires_at)
      IS DISTINCT FROM ROW(OLD.intent_id,OLD.station_id,OLD.organization_id,OLD.provider_ref,OLD.context_sha256,
      OLD.browser_hash,OLD.state_hash,OLD.created_at,OLD.expires_at)
      OR OLD.status IN ('completed','cancelled','expired','restart_required')
      OR NEW.revision<>OLD.revision+1 THEN
        RAISE EXCEPTION 'invalid browser flow binding';
    END IF;
    IF NOT ((OLD.status='prepared' AND NEW.status IN ('registered','cancelled','expired'))
      OR (OLD.status='registered' AND NEW.status IN ('exchanging','cancelled','expired'))
      OR (OLD.status='exchanging' AND NEW.status IN ('exchanging','cookie_pending','cancelled','expired','restart_required'))
      OR (OLD.status='cookie_pending' AND NEW.status IN ('completed','cancelled','expired','restart_required'))) THEN
        RAISE EXCEPTION 'invalid browser flow transition';
    END IF;
    IF (OLD.request_ref IS NULL AND NEW.request_ref IS NOT NULL AND
        NOT (OLD.status='prepared' AND NEW.status='registered'))
      OR (OLD.handoff_hash IS NULL AND NEW.handoff_hash IS NOT NULL AND
        NOT (OLD.status='registered' AND NEW.status='exchanging'))
      OR (OLD.session_id IS NULL AND NEW.session_id IS NOT NULL AND
        NOT (OLD.status='exchanging' AND NEW.status='cookie_pending'))
      OR (NEW.status IN ('registered','exchanging','cookie_pending','completed') AND NEW.expires_at<=clock_timestamp())
      OR (NEW.status='completed' AND NEW.session_expires_at<=clock_timestamp()) THEN
        RAISE EXCEPTION 'invalid browser flow authority';
    END IF;
    IF (OLD.request_ref IS NOT NULL AND NEW.request_ref IS NOT NULL AND
      ROW(NEW.request_ref,NEW.request_expires_at) IS DISTINCT FROM ROW(OLD.request_ref,OLD.request_expires_at))
      OR (OLD.handoff_hash IS NOT NULL AND NEW.handoff_hash IS DISTINCT FROM OLD.handoff_hash)
      OR (OLD.session_id IS NOT NULL AND ROW(NEW.session_id,NEW.session_expires_at)
        IS DISTINCT FROM ROW(OLD.session_id,OLD.session_expires_at))
      OR (OLD.attempted_at IS NOT NULL AND (NEW.attempted_at IS NULL OR NEW.attempted_at<OLD.attempted_at))
      OR (NEW.status<>'exchanging' AND ROW(NEW.attempted_at,NEW.recover_after)
        IS DISTINCT FROM ROW(OLD.attempted_at,OLD.recover_after)) THEN
        RAISE EXCEPTION 'invalid browser flow evidence';
    END IF;
    IF NEW.status='exchanging' AND
      (NEW.attempted_at<clock_timestamp()-interval '5 seconds' OR NEW.attempted_at>clock_timestamp()+interval '5 seconds'
       OR (OLD.status='exchanging' AND OLD.lease_expires_at>clock_timestamp())) THEN
        RAISE EXCEPTION 'invalid browser flow lease';
    END IF;
    RETURN NEW;
END;
$$;
CREATE TRIGGER business_browser_flow_guard BEFORE UPDATE ON studio.business_browser_flows
 FOR EACH ROW EXECUTE FUNCTION studio.guard_business_browser_flow();

CREATE FUNCTION studio.retain_business_browser_flow() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'browser flow evidence is retained';
END;
$$;
CREATE TRIGGER business_browser_flows_no_delete BEFORE DELETE ON studio.business_browser_flows
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER business_browser_flows_no_truncate BEFORE TRUNCATE ON studio.business_browser_flows
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();

CREATE TABLE studio.business_browser_flow_events (
    event_id uuid PRIMARY KEY,
    intent_id uuid NOT NULL REFERENCES studio.business_browser_flows(intent_id),
    revision bigint NOT NULL CHECK (revision>0),
    action text NOT NULL CHECK (action IN ('prepared','registered','exchanging','cookie_pending','completed','cancelled','expired','restart_required')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(intent_id,revision)
);
CREATE TRIGGER business_browser_flow_events_immutable BEFORE UPDATE OR DELETE ON studio.business_browser_flow_events
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER business_browser_flow_events_no_truncate BEFORE TRUNCATE ON studio.business_browser_flow_events
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();
