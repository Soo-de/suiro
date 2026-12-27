-- State changes, kept longer than the maps. One row is one change: when, what,
-- before, after, causes. Stored analyses are removed because they lack their
-- sources, without which the first causes would be wrong.
TRUNCATE analyses, analysis_path_sets, analysis_records;

-- The baseline in force when this one was saved; NULL when there was none. No
-- foreign key: that record may be removed.
ALTER TABLE analysis_records ADD COLUMN previous_id bigint;

CREATE TABLE events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz NOT NULL,
    environment bytea NOT NULL,
    kind text NOT NULL CHECK (kind IN ('source', 'analysis', 'paths')),
    analysis_id bigint REFERENCES analysis_records (id) ON DELETE CASCADE, -- NULL for a source
    source bytea,                      -- set for a source only
    before text,                       -- NULL: not known before
    after text,                        -- NULL: no longer registered
    causes json NOT NULL,              -- []model.Cause
    path_format integer,               -- both NULL on a paths event without
    path_dictionary bytea,             -- packets
    added bytea[]                      -- paths event only; NULL: not compared
);
CREATE INDEX events_analysis ON events (analysis_id);
CREATE INDEX events_source ON events (environment, source, id DESC) INCLUDE (after) WHERE kind = 'source';

-- The changed paths of a paths event, packed as analysis_path_sets.
CREATE TABLE event_path_sets (
    event_id bigint NOT NULL REFERENCES events (id) ON DELETE CASCADE,
    source bytea NOT NULL,
    body bytea NOT NULL,
    PRIMARY KEY (event_id, source)
);
ALTER TABLE event_path_sets ALTER COLUMN body SET STORAGE EXTERNAL;
