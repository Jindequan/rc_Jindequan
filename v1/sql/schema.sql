-- Notification Config Table
CREATE TABLE IF NOT EXISTS notification_config (
    id              SERIAL PRIMARY KEY,
    name            VARCHAR(255) NOT NULL UNIQUE,
    url             VARCHAR(2048) NOT NULL,
    method          VARCHAR(10) NOT NULL DEFAULT 'POST',
    common_headers  JSONB,
    timeout         INTEGER DEFAULT 30,
    max_retries     INTEGER DEFAULT 10,
    is_active       BOOLEAN DEFAULT TRUE,
    created_at      TIMESTAMP DEFAULT NOW()
);

-- Notification Task Table
CREATE TABLE IF NOT EXISTS notification_task (
    id              BIGSERIAL PRIMARY KEY,
    config_id       INTEGER REFERENCES notification_config(id),
    status          VARCHAR(20) NOT NULL DEFAULT 'pending',
    idempotent_key  VARCHAR(255),
    request_url     VARCHAR(2048),
    request_headers JSONB,
    request_body    JSONB,
    response_code   INTEGER,
    response_body   TEXT,
    retry_count     INTEGER DEFAULT 0,
    next_retry_at   TIMESTAMP,
    sent_at         TIMESTAMP,
    completed_at    TIMESTAMP,
    created_at      TIMESTAMP DEFAULT NOW()
);

-- Index for efficient task fetching
CREATE INDEX IF NOT EXISTS idx_task_status_retry ON notification_task(status, next_retry_at);
CREATE INDEX IF NOT EXISTS idx_task_created_at ON notification_task(created_at);

-- Ensure idempotency uniqueness per config
CREATE UNIQUE INDEX IF NOT EXISTS uniq_task_config_id_idempotent_key
ON notification_task (config_id, idempotent_key);

-- Sample Configs
INSERT INTO notification_config (name, url, method, common_headers) VALUES
    ('example-callback', 'https://httpbin.org/post', 'POST', '{"Content-Type": "application/json", "Authorization": "Bearer test-token"}')
ON CONFLICT (name) DO NOTHING;
