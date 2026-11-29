SET LOCAL lock_timeout = '5s';

-- Results an issue's sender counts itself (ADR 0036): its own link
-- tracker's clicks, one row per issue and source, replaced whole by each
-- report so a sender can re-send its counts to correct them. Counts only:
-- never a recipient, address or anything about one.
CREATE TABLE newsletter_reported_results (
    org_id        uuid        NOT NULL,
    issue_id      uuid        NOT NULL,
    source        text        NOT NULL CHECK (source ~ '^[a-z0-9][a-z0-9_-]{0,39}$'),
    clicks        bigint      NOT NULL CHECK (clicks >= 0),
    unique_clicks bigint      CHECK (unique_clicks >= 0 AND unique_clicks <= clicks),
    as_of         timestamptz NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (org_id, issue_id, source),
    FOREIGN KEY (org_id, issue_id) REFERENCES newsletter_issues (org_id, id) ON DELETE CASCADE
);
