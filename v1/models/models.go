package models

import "time"

type Config struct {
	ID            int                    `json:"id" db:"id"`
	Name          string                 `json:"name" db:"name"`
	URL           string                 `json:"url" db:"url"`
	Method        string                 `json:"method" db:"method"`
	CommonHeaders map[string]string      `json:"common_headers" db:"common_headers"`
	Timeout       int                    `json:"timeout" db:"timeout"`
	MaxRetries    int                    `json:"max_retries" db:"max_retries"`
	IsActive      bool                   `json:"is_active" db:"is_active"`
	CreatedAt     time.Time              `json:"created_at" db:"created_at"`
}

type Task struct {
	ID            int                    `json:"id" db:"id"`
	ConfigID      int                    `json:"config_id" db:"config_id"`
	Status        string                 `json:"status" db:"status"`
	IdempotentKey string                 `json:"idempotent_key" db:"idempotent_key"`
	RequestURL    string                 `json:"request_url" db:"request_url"`
	RequestHeaders map[string]string     `json:"request_headers" db:"request_headers"`
	RequestBody   map[string]interface{} `json:"request_body" db:"request_body"`
	ResponseCode  int                    `json:"response_code" db:"response_code"`
	ResponseBody  string                 `json:"response_body" db:"response_body"`
	RetryCount    int                    `json:"retry_count" db:"retry_count"`
	NextRetryAt   *time.Time             `json:"next_retry_at" db:"next_retry_at"`
	SentAt        *time.Time             `json:"sent_at" db:"sent_at"`
	CompletedAt   *time.Time             `json:"completed_at" db:"completed_at"`
	CreatedAt     time.Time              `json:"created_at" db:"created_at"`
}

const (
	StatusPending   = "pending"
	StatusSending   = "sending"
	StatusSuccess   = "success"
	StatusFailed    = "failed"
	StatusAbandoned = "abandoned"
)
