ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS claude_subagent_routing_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS claude_code_version VARCHAR(40) NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS claude_code_sample_days (
    sample_day DATE PRIMARY KEY,
    watermark BIGINT NOT NULL
);

CREATE TABLE IF NOT EXISTS claude_code_version_samples (
    sample_day DATE NOT NULL REFERENCES claude_code_sample_days(sample_day),
    version VARCHAR(40) NOT NULL,
    first_seen TIMESTAMPTZ NOT NULL,
    last_seen TIMESTAMPTZ NOT NULL,
    sample_count INTEGER NOT NULL,
    key_count INTEGER NOT NULL,
    PRIMARY KEY (sample_day, version)
);
