-- What retention asks before it deletes. Stored results are removed, not
-- converted: a map without its inputs here would not protect the bodies it
-- rests on. The next run makes them again. IDs go on; reads are untouched.
TRUNCATE analyses, analysis_path_sets, analysis_records, events, event_path_sets;

-- The reads each analysis rests on (Analysis.Inputs).
CREATE TABLE analysis_inputs (
    analysis_id bigint NOT NULL REFERENCES analyses (id) ON DELETE CASCADE,
    source bytea NOT NULL,
    pull_request bigint NOT NULL,  -- 0 for the target branch
    digest bytea NOT NULL,         -- no foreign key, as reads.digest
    PRIMARY KEY (analysis_id, source, pull_request)
);
CREATE INDEX analysis_inputs_digest ON analysis_inputs (digest);

-- When the body was last saved or loaded; bodies stored before count as used now.
ALTER TABLE read_bodies ADD COLUMN last_used_at timestamptz NOT NULL DEFAULT now();
ALTER TABLE read_bodies ALTER COLUMN last_used_at DROP DEFAULT;
