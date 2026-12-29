-- Operator-only preview factors. No seeded rate or fallback to lab pricing.
BEGIN;
CREATE TABLE relay.pricing_conversions (
    version bigint PRIMARY KEY CHECK (version > 0),
    beans_per_yuan numeric CHECK (beans_per_yuan > 0 AND beans_per_yuan < 1000000000 AND scale(beans_per_yuan) <= 6),
    points_per_yuan numeric CHECK (points_per_yuan > 0 AND points_per_yuan < 1000000000 AND scale(points_per_yuan) <= 6),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
COMMIT;
