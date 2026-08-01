-- migrate:up

-- Where a config's geometry came from, and whether a human has checked it.
--
-- Without this there is no way to tell a hand-verified start line from a
-- guessed one, which blocks every way of improving the catalog: an importer
-- can't avoid overwriting good data with worse, a derivation job can't tell
-- what it is allowed to replace, and user submissions can't be accepted at
-- all because they would be indistinguishable from curated rows.
--
--   seed    - the original curated catalog
--   osm     - imported from OpenStreetMap
--   derived - computed from uploaded telemetry
--   user    - submitted or edited by a driver
--
-- The default is 'user' because the only writer today is the API, and a
-- config created through it is by definition user-supplied. Importers and
-- jobs set their own value explicitly.
ALTER TABLE track_configs
  ADD COLUMN geometry_source text NOT NULL DEFAULT 'user',
  ADD COLUMN geometry_verified_at timestamp with time zone,
  ADD COLUMN geometry_verified_by uuid;

ALTER TABLE track_configs
  ADD CONSTRAINT track_configs_geometry_source_check
  CHECK (geometry_source IN ('seed', 'osm', 'derived', 'user'));

-- Everything that exists right now came from the seed migration.
UPDATE track_configs SET geometry_source = 'seed';

-- The lookup a derivation or import job makes: "which configs may I touch".
CREATE INDEX idx_track_configs_geometry_source
  ON track_configs (geometry_source)
  WHERE deleted = false;

-- migrate:down

DROP INDEX IF EXISTS idx_track_configs_geometry_source;

ALTER TABLE track_configs
  DROP CONSTRAINT IF EXISTS track_configs_geometry_source_check;

ALTER TABLE track_configs
  DROP COLUMN IF EXISTS geometry_verified_by,
  DROP COLUMN IF EXISTS geometry_verified_at,
  DROP COLUMN IF EXISTS geometry_source;
