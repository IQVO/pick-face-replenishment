-- 0004_site_sku_demand.up.sql: the demand-cover policy (ADR 0015).
--
-- policies gains its kind and the DEMAND_COVER parameters. Additive: every
-- existing row is a MIN_MAX policy, which is exactly what it was; a MIN_MAX
-- row keeps NULL cover parameters, a DEMAND_COVER row carries both (each at
-- least one day) and keeps the MIN_MAX columns at their sentinels (0, 1, 1).
ALTER TABLE policies
    ADD COLUMN kind                 TEXT   NOT NULL DEFAULT 'MIN_MAX'
        CHECK (kind IN ('MIN_MAX', 'DEMAND_COVER')),
    ADD COLUMN target_days_of_cover BIGINT,
    ADD COLUMN demand_window_days   BIGINT,
    ADD CONSTRAINT policies_cover_params_only_demand_cover
        CHECK (kind = 'DEMAND_COVER'
               OR (target_days_of_cover IS NULL AND demand_window_days IS NULL)),
    ADD CONSTRAINT policies_cover_params_valid
        CHECK (kind = 'MIN_MAX' OR (target_days_of_cover >= 1 AND demand_window_days >= 1));

-- site_sku_demand_lines: the per-line demand copy of order-management's
-- SiteSkuDemandChanged projection (ADR 0015), one row per (site, SKU, source
-- order line) — its current demanded units and state. A REMOVED row stays
-- (history), it just no longer counts as demand.
CREATE TABLE site_sku_demand_lines (
    site_code          TEXT COLLATE "C" NOT NULL,
    sku                TEXT COLLATE "C" NOT NULL,
    source_order_id    TEXT COLLATE "C" NOT NULL,
    line_no            BIGINT      NOT NULL CHECK (line_no >= 1),
    demanded_units     BIGINT      NOT NULL CHECK (demanded_units >= 1),
    state              TEXT        NOT NULL CHECK (state IN ('ACTIVE', 'REMOVED')),
    due_at             TIMESTAMPTZ NOT NULL,
    assignment_version TEXT        NOT NULL,
    last_event_id      TEXT COLLATE "C" NOT NULL,
    last_event_time    TIMESTAMPTZ NOT NULL,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (site_code, sku, source_order_id, line_no)
);

-- site_sku_demand_history: one row per APPLIED event, the timestamped signed
-- delta (+demanded_units for ACTIVE, -demanded_units for REMOVED) the rolling
-- demand rate is derived over (ADR 0015): the net sum of the trailing window
-- divided by the window's days.
CREATE TABLE site_sku_demand_history (
    site_code   TEXT COLLATE "C" NOT NULL,
    sku         TEXT COLLATE "C" NOT NULL,
    event_id    TEXT COLLATE "C" NOT NULL,
    ts          TIMESTAMPTZ NOT NULL,
    delta_units BIGINT      NOT NULL,
    PRIMARY KEY (site_code, sku, event_id)
);

-- The rolling rate reads one (site, SKU)'s trailing window in one scan.
CREATE INDEX idx_site_sku_demand_history_window
    ON site_sku_demand_history (site_code, sku, ts);
