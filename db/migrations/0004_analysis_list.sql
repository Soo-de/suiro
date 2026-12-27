-- The short record of every analysis: what a list shows, counted at save, so
-- that listing opens no document and no packet. It outlives the analyses row,
-- which holds the full map. Stored analyses are removed, not converted: the next
-- run makes them again. IDs go on; reads and read_bodies are untouched.
TRUNCATE analyses, analysis_path_sets;
CREATE TABLE analysis_records (
    id bigint PRIMARY KEY,             -- analyses.id; no foreign key, that row may be gone
    environment bytea NOT NULL,
    kind text NOT NULL,
    status text NOT NULL,
    pr_repo_url bytea,
    pr_number bigint,
    created_at timestamptz NOT NULL,
    tool_version bytea NOT NULL,
    compared boolean NOT NULL,         -- Analysis.Base is not 0
    paths_allow integer NOT NULL,
    paths_deny integer NOT NULL,
    paths_placement integer NOT NULL,
    paths_unknown integer NOT NULL,
    new_findings integer NOT NULL
);
CREATE INDEX analysis_records_environment ON analysis_records (environment, id);
