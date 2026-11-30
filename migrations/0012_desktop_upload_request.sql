-- Bind all original write parameters before the first storage request. Empty
-- means a historical registration whose full request was never recorded.
ALTER TABLE studio.desktop_artifact_uploads ADD COLUMN request_sha256 text NOT NULL DEFAULT ''
    CHECK (request_sha256 = '' OR request_sha256 ~ '^[0-9a-f]{64}$');
-- guard_desktop_artifact_upload compares all non-transition columns, so the
-- new descriptor is immutable without replacing any historical trigger body.
