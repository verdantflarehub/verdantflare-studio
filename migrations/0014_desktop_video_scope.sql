-- Add one compiled native business profile without rewriting history or
-- changing any connection, preparation, permission or consumption binding.
ALTER TABLE studio.desktop_native_preparations
    DROP CONSTRAINT desktop_native_preparations_scope_id_check,
    ADD CONSTRAINT desktop_native_preparations_scope_id_check
        CHECK (scope_id IN ('workbuddy-b01-v1', 'workbuddy-b02-v1'));

ALTER TABLE studio.desktop_connections
    DROP CONSTRAINT desktop_connection_mode_fields,
    ADD CONSTRAINT desktop_connection_mode_fields CHECK (
        (connection_mode = 'managed_install' AND intent_id IS NOT NULL AND release_id IS NOT NULL AND manifest_sha256 IS NOT NULL AND native_preparation_id IS NULL)
        OR (connection_mode = 'native_mcp' AND intent_id IS NULL AND release_id IS NULL AND manifest_sha256 IS NULL AND native_preparation_id IS NOT NULL
            AND host_product_id='workbuddy' AND scope_id IN ('workbuddy-b01-v1', 'workbuddy-b02-v1')));
