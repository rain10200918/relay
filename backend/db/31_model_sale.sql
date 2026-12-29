-- Customer-facing list prices. No automatic conversion from provider offers
-- and no dependency on the local simulator's order / wallet fixtures.
BEGIN;
CREATE TABLE relay.model_sale_versions (
    model text NOT NULL CHECK (btrim(model) <> ''),
    version bigint NOT NULL CHECK (version > 0),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (model, version)
);
CREATE TABLE relay.model_sale_rates (
    model text NOT NULL,
    version bigint NOT NULL,
    resolution text NOT NULL CHECK (resolution = '*' OR resolution ~ '^[0-9]{1,5}([.][0-9]{1,3})?[pk]$'),
    billing text NOT NULL CHECK (billing IN ('per_video', 'per_second', 'per_image')),
    unit_mu bigint NOT NULL CHECK (unit_mu BETWEEN 0 AND 1000000000000),
    PRIMARY KEY (model, version, resolution),
    FOREIGN KEY (model, version) REFERENCES relay.model_sale_versions(model, version)
);
COMMIT;
