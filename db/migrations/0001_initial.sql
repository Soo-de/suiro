-- Columns holding a Go string are bytea, not text: text rejects U+0000, which
-- a manifest can carry, and invalid UTF-8; bytea compares byte by byte, which
-- is the canonical order. kind, status and verdict are fixed enums.

CREATE TABLE analyses (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    environment bytea NOT NULL,
    kind text NOT NULL CHECK (kind IN ('baseline', 'pr')),
    status text NOT NULL CHECK (status IN ('done', 'partial', 'no_preview', 'failed')),
    fingerprint bytea NOT NULL,
    pr_repo_url bytea,             -- PullRequest.RepoURL; NULL when PullRequest is nil
    pr_number bigint,              -- PullRequest.Number; NULL when PullRequest is nil
    created_at timestamptz NOT NULL,
    -- json, not jsonb: jsonb rejects the U+0000 a manifest can carry.
    document json NOT NULL         -- the Analysis without ID, CreatedAt and Paths
);
CREATE INDEX analyses_baselines ON analyses (environment, id) WHERE kind = 'baseline';
CREATE INDEX analyses_baselines_in_force ON analyses (environment, id) WHERE kind = 'baseline' AND status IN ('done', 'partial');
CREATE INDEX analyses_pull_requests ON analyses (environment, pr_repo_url, pr_number, id) WHERE kind = 'pr';

CREATE TABLE analysis_endpoints (
    analysis_id bigint NOT NULL REFERENCES analyses (id) ON DELETE CASCADE,
    key bytea NOT NULL,
    namespace bytea,               -- set only for a workload with a non-empty namespace
    node_groups bytea[] NOT NULL,  -- non-empty NodeGroup of each class, in class order
    PRIMARY KEY (analysis_id, key)
);

CREATE TABLE analysis_paths (
    analysis_id bigint NOT NULL REFERENCES analyses (id) ON DELETE CASCADE,
    source bytea NOT NULL,
    destination bytea NOT NULL,
    protocol bytea NOT NULL,
    port_from integer NOT NULL,
    port_to integer NOT NULL,
    verdict text NOT NULL,
    path json NOT NULL,            -- the whole model.Path
    PRIMARY KEY (analysis_id, source, destination, protocol, port_from)
);

-- One body per digest. reads.digest has no foreign key, so retention can
-- remove a body on its own.
CREATE TABLE read_bodies (
    digest bytea PRIMARY KEY,
    body bytea NOT NULL            -- JSON {"objects":…,"problems":…}
);

CREATE TABLE reads (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source bytea NOT NULL,
    pull_request bigint NOT NULL,
    pull_request_info json,        -- *model.PullRequest; NULL when nil
    revision bytea NOT NULL,
    digest bytea NOT NULL,
    contract_version integer NOT NULL,
    read_started_at timestamptz NOT NULL,
    read_finished_at timestamptz NOT NULL,
    last_complete_at timestamptz NOT NULL
);
CREATE INDEX reads_key ON reads (source, pull_request, id);
CREATE INDEX reads_key_digest ON reads (source, pull_request, digest, id);
