DROP INDEX IF EXISTS idx_site_sku_demand_history_window;
DROP TABLE IF EXISTS site_sku_demand_history;
DROP TABLE IF EXISTS site_sku_demand_lines;
ALTER TABLE policies
    DROP CONSTRAINT IF EXISTS policies_cover_params_valid,
    DROP CONSTRAINT IF EXISTS policies_cover_params_only_demand_cover,
    DROP COLUMN IF EXISTS demand_window_days,
    DROP COLUMN IF EXISTS target_days_of_cover,
    DROP COLUMN IF EXISTS kind;
