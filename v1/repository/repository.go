package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"api-notify/errors"
	"api-notify/models"
)

// Repository 接口定义
type Repository interface {
	GetConfigByName(ctx context.Context, name string) (*models.Config, error)
	GetConfigByID(ctx context.Context, id int) (*models.Config, error)
	CreateTask(ctx context.Context, task *models.Task) error
	GetTaskByID(ctx context.Context, id int) (*models.Task, error)
	FetchPendingTasks(ctx context.Context, limit int) ([]*models.Task, error)
	MarkSending(ctx context.Context, taskID int) error
	MarkSuccess(ctx context.Context, taskID int, code int, body string) error
	ScheduleRetry(ctx context.Context, taskID int, retryCount int, nextRetry time.Time) error
	MarkAbandoned(ctx context.Context, taskID int) error
}

type RepositoryImpl struct {
	db *sql.DB
}

func NewRepository(db *sql.DB) Repository {
	return &RepositoryImpl{db: db}
}

func (r *RepositoryImpl) GetConfigByName(ctx context.Context, name string) (*models.Config, error) {
	var c models.Config
	var headersJSON []byte

	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, url, method, common_headers, timeout, max_retries, is_active, created_at
		 FROM notification_config WHERE name = $1`, name).
		Scan(&c.ID, &c.Name, &c.URL, &c.Method, &headersJSON,
			&c.Timeout, &c.MaxRetries, &c.IsActive, &c.CreatedAt)

	if err == sql.ErrNoRows {
		return nil, errors.ErrConfigNotFound
	}
	if err != nil {
		return nil, errors.Wrap(err, errors.ErrCodeDatabaseError, "query config failed")
	}

	if !c.IsActive {
		return nil, errors.ErrConfigInactive
	}

	if headersJSON != nil {
		json.Unmarshal(headersJSON, &c.CommonHeaders)
	}
	return &c, nil
}

func (r *RepositoryImpl) GetConfigByID(ctx context.Context, id int) (*models.Config, error) {
	var c models.Config
	var headersJSON []byte

	err := r.db.QueryRowContext(ctx,
		`SELECT id, name, url, method, common_headers, timeout, max_retries, is_active, created_at
		 FROM notification_config WHERE id = $1`, id).
		Scan(&c.ID, &c.Name, &c.URL, &c.Method, &headersJSON,
			&c.Timeout, &c.MaxRetries, &c.IsActive, &c.CreatedAt)

	if err == sql.ErrNoRows {
		return nil, errors.Wrap(err, errors.ErrCodeConfigNotFound, "config not found")
	}
	if err != nil {
		return nil, errors.Wrap(err, errors.ErrCodeDatabaseError, "query config failed")
	}

	if headersJSON != nil {
		json.Unmarshal(headersJSON, &c.CommonHeaders)
	}
	return &c, nil
}

func (r *RepositoryImpl) CreateTask(ctx context.Context, task *models.Task) error {
	headersJSON, _ := json.Marshal(task.RequestHeaders)
	bodyJSON, _ := json.Marshal(task.RequestBody)

	var nextRetry interface{}
	if task.NextRetryAt != nil {
		nextRetry = *task.NextRetryAt
	} else {
		nextRetry = nil
	}

	// Convert empty string to NULL for idempotent_key to allow multiple tasks without keys
	var idempotentKey interface{}
	if task.IdempotentKey == "" {
		idempotentKey = nil
	} else {
		idempotentKey = task.IdempotentKey
	}

	query := `
		INSERT INTO notification_task
		(config_id, status, idempotent_key, request_url, request_headers, request_body, next_retry_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (config_id, idempotent_key) DO UPDATE
			SET id = notification_task.id
		RETURNING id, created_at`

	err := r.db.QueryRowContext(ctx, query,
		task.ConfigID, models.StatusPending, idempotentKey,
		task.RequestURL, headersJSON, bodyJSON, nextRetry).
		Scan(&task.ID, &task.CreatedAt)

	return err
}

func (r *RepositoryImpl) GetTaskByID(ctx context.Context, id int) (*models.Task, error) {
	var t models.Task
	var headersJSON, bodyJSON []byte
	var idempotentKey, responseBody sql.NullString
	var responseCode sql.NullInt32
	var nextRetryAtTime, sentAtTime, completedAtTime sql.NullTime

	err := r.db.QueryRowContext(ctx,
		`SELECT id, config_id, status, idempotent_key, request_url, request_headers, request_body,
				 response_code, response_body, retry_count, next_retry_at, sent_at, completed_at, created_at
		 FROM notification_task WHERE id = $1`, id).
		Scan(&t.ID, &t.ConfigID, &t.Status, &idempotentKey, &t.RequestURL,
			&headersJSON, &bodyJSON, &responseCode, &responseBody,
			&t.RetryCount, &nextRetryAtTime, &sentAtTime, &completedAtTime, &t.CreatedAt)

	if err == sql.ErrNoRows {
		return nil, errors.ErrTaskNotFound
	}
	if err != nil {
		return nil, errors.Wrap(err, errors.ErrCodeDatabaseError, "query task failed")
	}

	if headersJSON != nil {
		json.Unmarshal(headersJSON, &t.RequestHeaders)
	}
	if bodyJSON != nil {
		json.Unmarshal(bodyJSON, &t.RequestBody)
	}
	if idempotentKey.Valid {
		t.IdempotentKey = idempotentKey.String
	}
	if responseCode.Valid {
		t.ResponseCode = int(responseCode.Int32)
	}
	if responseBody.Valid {
		t.ResponseBody = responseBody.String
	}
	if nextRetryAtTime.Valid {
		t.NextRetryAt = &nextRetryAtTime.Time
	}
	if sentAtTime.Valid {
		t.SentAt = &sentAtTime.Time
	}
	if completedAtTime.Valid {
		t.CompletedAt = &completedAtTime.Time
	}

	return &t, nil
}

func (r *RepositoryImpl) FetchPendingTasks(ctx context.Context, limit int) ([]*models.Task, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	query := `
		SELECT id, config_id, request_url, request_headers, request_body, retry_count
		FROM notification_task
		WHERE status = $1 AND next_retry_at <= NOW()
		ORDER BY created_at
		LIMIT $2
		FOR UPDATE SKIP LOCKED`

	rows, err := tx.QueryContext(ctx, query, models.StatusPending, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var taskIDs []int
	var tasks []*models.Task
	for rows.Next() {
		var t models.Task
		var headersJSON, bodyJSON []byte
		if err := rows.Scan(&t.ID, &t.ConfigID, &t.RequestURL, &headersJSON, &bodyJSON, &t.RetryCount); err != nil {
			continue
		}
		json.Unmarshal(headersJSON, &t.RequestHeaders)
		json.Unmarshal(bodyJSON, &t.RequestBody)
		taskIDs = append(taskIDs, t.ID)
		tasks = append(tasks, &t)
	}

	// Mark all fetched tasks as sending within the same transaction
	for _, taskID := range taskIDs {
		if _, err := tx.ExecContext(ctx,
			`UPDATE notification_task SET status = $1, sent_at = NOW() WHERE id = $2`,
			models.StatusSending, taskID); err != nil {
			return nil, err
		}
	}

	// Commit to release locks and persist status changes
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return tasks, nil
}

func (r *RepositoryImpl) MarkSending(ctx context.Context, taskID int) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE notification_task SET status = $1, sent_at = NOW() WHERE id = $2`,
		models.StatusSending, taskID)
	return err
}

func (r *RepositoryImpl) MarkSuccess(ctx context.Context, taskID int, code int, body string) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE notification_task SET status = $1, response_code = $2, response_body = $3,
				 completed_at = NOW() WHERE id = $4`,
		models.StatusSuccess, code, truncateBody(body), taskID)
	return err
}

func (r *RepositoryImpl) ScheduleRetry(ctx context.Context, taskID int, retryCount int, nextRetry time.Time) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE notification_task SET status = $1, retry_count = $2, next_retry_at = $3
		 WHERE id = $4`, models.StatusPending, retryCount, nextRetry, taskID)
	return err
}

func (r *RepositoryImpl) MarkAbandoned(ctx context.Context, taskID int) error {
	_, err := r.db.ExecContext(ctx,
		`UPDATE notification_task SET status = $1, completed_at = NOW() WHERE id = $2`,
		models.StatusAbandoned, taskID)
	return err
}

func truncateBody(body string) string {
	const maxLen = 1000
	if len(body) > maxLen {
		return body[:maxLen] + "...(truncated)"
	}
	return body
}
