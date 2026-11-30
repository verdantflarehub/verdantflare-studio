CREATE TABLE studio.oauth_browser_requests (
    request_id uuid PRIMARY KEY,
    station_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    original_query text NOT NULL CHECK (octet_length(original_query) BETWEEN 1 AND 16384),
    redirect_uri text NOT NULL,
    original_state text NOT NULL CHECK (octet_length(original_state) BETWEEN 1 AND 1024),
    browser_hash bytea NOT NULL CHECK (octet_length(browser_hash)=32),
    created_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL CHECK (expires_at>created_at AND expires_at<=created_at+interval '5 minutes'),
    status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','fetching','model','deciding','decided')),
    revision bigint NOT NULL DEFAULT 1 CHECK (revision>0),
    business_hash bytea CHECK (octet_length(business_hash)=32),
    lease_id uuid,
    lease_expires_at timestamptz,
    authorization_id uuid,
    model_expires_at timestamptz,
    decision text CHECK (decision IN ('allow','deny')),
    decision_started_at timestamptz,
    decided_at timestamptz,
    CHECK (
      (status='pending' AND business_hash IS NULL AND lease_id IS NULL AND lease_expires_at IS NULL AND authorization_id IS NULL AND model_expires_at IS NULL AND decision IS NULL AND decision_started_at IS NULL AND decided_at IS NULL) OR
      (status='fetching' AND business_hash IS NOT NULL AND lease_id IS NOT NULL AND lease_expires_at IS NOT NULL AND authorization_id IS NULL AND model_expires_at IS NULL AND decision IS NULL AND decision_started_at IS NULL AND decided_at IS NULL) OR
      (status='model' AND business_hash IS NOT NULL AND lease_id IS NULL AND lease_expires_at IS NULL AND authorization_id IS NOT NULL AND model_expires_at IS NOT NULL AND decision IS NULL AND decision_started_at IS NULL AND decided_at IS NULL) OR
      (status='deciding' AND business_hash IS NOT NULL AND lease_id IS NULL AND lease_expires_at IS NULL AND authorization_id IS NOT NULL AND model_expires_at IS NOT NULL AND decision IS NOT NULL AND decision_started_at IS NOT NULL AND decided_at IS NULL) OR
      (status='decided' AND business_hash IS NOT NULL AND lease_id IS NULL AND lease_expires_at IS NULL AND authorization_id IS NOT NULL AND model_expires_at IS NOT NULL AND decision IS NOT NULL AND decision_started_at IS NOT NULL AND decided_at IS NOT NULL)
    ),
    CHECK (model_expires_at IS NULL OR model_expires_at<=expires_at)
);

CREATE FUNCTION studio.guard_oauth_browser_request() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP='INSERT' THEN
        IF NEW.status<>'pending' OR NEW.revision<>1 OR NEW.created_at>clock_timestamp() OR NEW.expires_at<=clock_timestamp() THEN
            RAISE EXCEPTION 'invalid original OAuth request';
        END IF;
        RETURN NEW;
    END IF;
    IF (NEW.request_id,NEW.station_id,NEW.connection_id,NEW.original_query,NEW.redirect_uri,NEW.original_state,NEW.browser_hash,NEW.created_at,NEW.expires_at)
       IS DISTINCT FROM (OLD.request_id,OLD.station_id,OLD.connection_id,OLD.original_query,OLD.redirect_uri,OLD.original_state,OLD.browser_hash,OLD.created_at,OLD.expires_at)
       OR NEW.revision<>OLD.revision+1 OR NEW.expires_at<=clock_timestamp()
       OR (OLD.business_hash IS NOT NULL AND NEW.business_hash IS DISTINCT FROM OLD.business_hash) THEN
        RAISE EXCEPTION 'immutable original OAuth request';
    END IF;
    IF NEW.status='fetching' AND (OLD.status IN ('pending','model') OR (OLD.status='fetching' AND OLD.lease_expires_at<=clock_timestamp()))
       AND NEW.lease_id IS DISTINCT FROM OLD.lease_id AND NEW.lease_expires_at>clock_timestamp()
       AND NEW.lease_expires_at<=clock_timestamp()+interval '4 seconds' THEN
        RETURN NEW;
    END IF;
    IF OLD.status='fetching' AND NEW.status='model' AND OLD.lease_expires_at>clock_timestamp()
       AND NEW.model_expires_at>clock_timestamp() THEN
        RETURN NEW;
    END IF;
    IF OLD.status='model' AND NEW.status='deciding' AND OLD.model_expires_at>clock_timestamp()
       AND (NEW.authorization_id,NEW.model_expires_at) IS NOT DISTINCT FROM (OLD.authorization_id,OLD.model_expires_at)
       AND NEW.decision_started_at<=clock_timestamp() AND NEW.decision_started_at>=OLD.created_at THEN
        RETURN NEW;
    END IF;
    IF OLD.status='deciding' AND NEW.status='decided'
       AND (NEW.authorization_id,NEW.model_expires_at,NEW.decision,NEW.decision_started_at)
       IS NOT DISTINCT FROM (OLD.authorization_id,OLD.model_expires_at,OLD.decision,OLD.decision_started_at)
       AND NEW.decided_at>=OLD.decision_started_at AND NEW.decided_at<=clock_timestamp() THEN
        RETURN NEW;
    END IF;
    RAISE EXCEPTION 'invalid OAuth request transition';
END;
$$;
CREATE TRIGGER oauth_browser_request_guard BEFORE INSERT OR UPDATE ON studio.oauth_browser_requests
 FOR EACH ROW EXECUTE FUNCTION studio.guard_oauth_browser_request();
CREATE TRIGGER oauth_browser_requests_no_delete BEFORE DELETE ON studio.oauth_browser_requests
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER oauth_browser_requests_no_truncate BEFORE TRUNCATE ON studio.oauth_browser_requests
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();

CREATE TABLE studio.oauth_browser_request_events (
    event_id uuid PRIMARY KEY,
    request_id uuid NOT NULL REFERENCES studio.oauth_browser_requests(request_id),
    revision bigint NOT NULL CHECK (revision>0),
    action text NOT NULL CHECK (action IN ('pending','fetching','model','deciding','decided')),
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    UNIQUE(request_id,revision)
);
CREATE TRIGGER oauth_browser_request_events_immutable BEFORE UPDATE OR DELETE ON studio.oauth_browser_request_events
 FOR EACH ROW EXECUTE FUNCTION studio.retain_business_browser_flow();
CREATE TRIGGER oauth_browser_request_events_no_truncate BEFORE TRUNCATE ON studio.oauth_browser_request_events
 FOR EACH STATEMENT EXECUTE FUNCTION studio.retain_business_browser_flow();
