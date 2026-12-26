-- Paths and changes move from one row per path to one compressed packet per
-- source (see internal/pathset). Stored analyses are removed, not converted:
-- the next run makes them again. TRUNCATE keeps the ID sequence, so new IDs
-- stay larger than old ones; reads and read_bodies are untouched.
TRUNCATE analyses, analysis_paths, analysis_endpoints;
DROP TABLE analysis_paths;
DROP TABLE analysis_endpoints;

-- The document column now holds the Analysis without ID, CreatedAt, Paths and
-- Changes.
ALTER TABLE analyses
    ADD COLUMN path_format integer NOT NULL,
    ADD COLUMN path_dictionary bytea NOT NULL;

CREATE TABLE analysis_path_sets (
    analysis_id bigint NOT NULL REFERENCES analyses (id) ON DELETE CASCADE,
    source bytea NOT NULL,
    body bytea NOT NULL,
    PRIMARY KEY (analysis_id, source)
);
-- The body is compressed already.
ALTER TABLE analysis_path_sets ALTER COLUMN body SET STORAGE EXTERNAL;
