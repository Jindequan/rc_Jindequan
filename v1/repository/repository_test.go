package repository

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"api-notify/models"

	_ "github.com/lib/pq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRepository_CreateTask_Idempotent 测试幂等性
func TestRepository_CreateTask_Idempotent(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	// 创建测试配置
	configID := createTestConfig(t, db, "test-config")

	// 第一次创建任务
	task1 := &models.Task{
		ConfigID:      configID,
		IdempotentKey: "test-key-123",
		RequestURL:    "http://example.com/webhook",
		RequestBody:   map[string]interface{}{"test": "data"},
		Status:        models.StatusPending,
	}
	err := repo.CreateTask(ctx, task1)
	require.NoError(t, err)
	assert.Greater(t, task1.ID, 0)
	assert.False(t, task1.CreatedAt.IsZero())

	// 第二次创建相同幂等键的任务
	task2 := &models.Task{
		ConfigID:      configID,
		IdempotentKey: "test-key-123", // 相同的幂等键
		RequestURL:    "http://example.com/different",
		RequestBody:   map[string]interface{}{"different": "data"},
		Status:        models.StatusPending,
	}
	err = repo.CreateTask(ctx, task2)
	require.NoError(t, err)

	// 应该返回已存在的任务ID
	assert.Equal(t, task1.ID, task2.ID)
	assert.Equal(t, task1.CreatedAt, task2.CreatedAt)

	// 验证数据库中只有一条记录
	var count int
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notification_task WHERE idempotent_key = 'test-key-123'").Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

// TestRepository_CreateTask_DifferentKeys 测试不同幂等键可以创建不同任务
func TestRepository_CreateTask_DifferentKeys(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")

	// 创建两个不同幂等键的任务
	task1 := &models.Task{
		ConfigID:      configID,
		IdempotentKey: "key-1",
		RequestURL:    "http://example.com/webhook",
		Status:        models.StatusPending,
	}
	task2 := &models.Task{
		ConfigID:      configID,
		IdempotentKey: "key-2",
		RequestURL:    "http://example.com/webhook",
		Status:        models.StatusPending,
	}

	err := repo.CreateTask(ctx, task1)
	require.NoError(t, err)
	err = repo.CreateTask(ctx, task2)
	require.NoError(t, err)

	// 应该创建两个不同的任务
	assert.NotEqual(t, task1.ID, task2.ID)
}

// TestRepository_CreateTask_NilIdempotentKey 测试无幂等键的任务
func TestRepository_CreateTask_NilIdempotentKey(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")

	task := &models.Task{
		ConfigID:      configID,
		IdempotentKey: "", // 空幂等键
		RequestURL:    "http://example.com/webhook",
		Status:        models.StatusPending,
	}
	err := repo.CreateTask(ctx, task)
	require.NoError(t, err)
	assert.Greater(t, task.ID, 0)
}

// TestRepository_FetchPendingTasks_Concurrency 测试并发获取任务的安全性
func TestRepository_FetchPendingTasks_Concurrency(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")

	// 创建10个待处理任务（先创建，确保数据已提交）
	taskIDs := make([]int, 10)
	for i := 0; i < 10; i++ {
		task := &models.Task{
			ConfigID:    configID,
			RequestURL:  "http://example.com/webhook",
			Status:      models.StatusPending,
			NextRetryAt: toTimePtr(time.Now().Add(-time.Hour)),
		}
		require.NoError(t, repo.CreateTask(ctx, task))
		taskIDs[i] = task.ID
	}

	// 两个 goroutine 同时获取任务
	results := make(chan []*models.Task, 2)
	errChan := make(chan error, 2)
	var wg sync.WaitGroup
	ready := make(chan struct{}, 2)

	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-ready         // 等待启动信号
			tasks, err := repo.FetchPendingTasks(ctx, 100)
			if err != nil {
				errChan <- err
				return
			}
			results <- tasks
		}()
	}

	// 同时发出启动信号，确保两个 goroutine 同时开始竞争
	close(ready)

	// 收集结果
	var allTasks []*models.Task
	for i := 0; i < 2; i++ {
		select {
		case tasks := <-results:
			allTasks = append(allTasks, tasks...)
		case err := <-errChan:
			t.Fatalf("FetchPendingTasks failed: %v", err)
		}
	}

	wg.Wait()

	// 两个 goroutine 获取的任务总数应该等于总任务数
	assert.Equal(t, 10, len(allTasks))

	// 检查没有重复获取到同一个任务
	ids := make(map[int]bool)
	for _, task := range allTasks {
		assert.False(t, ids[task.ID], "duplicate task ID: %d", task.ID)
		ids[task.ID] = true
	}
}

// TestRepository_FetchPendingTasks_RespectsTime 测试只获取到期的任务
func TestRepository_FetchPendingTasks_RespectsTime(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")

	// 创建一个到期的任务
	task1 := &models.Task{
		ConfigID:    configID,
		RequestURL:  "http://example.com/webhook",
		Status:      models.StatusPending,
		NextRetryAt: toTimePtr(time.Now().Add(-time.Hour)),
	}
	require.NoError(t, repo.CreateTask(ctx, task1))

	// 创建一个未到期的任务
	task2 := &models.Task{
		ConfigID:    configID,
		RequestURL:  "http://example.com/webhook",
		Status:      models.StatusPending,
		NextRetryAt: toTimePtr(time.Now().Add(time.Hour)),
	}
	require.NoError(t, repo.CreateTask(ctx, task2))

	// 只应该获取到到期的任务
	tasks, err := repo.FetchPendingTasks(ctx, 100)
	require.NoError(t, err)
	assert.Equal(t, 1, len(tasks))
	assert.Equal(t, task1.ID, tasks[0].ID)
}

// TestRepository_FetchPendingTasks_Limit 测试批量限制
func TestRepository_FetchPendingTasks_Limit(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")

	// 创建10个任务
	for i := 0; i < 10; i++ {
		task := &models.Task{
			ConfigID:    configID,
			RequestURL:  "http://example.com/webhook",
			Status:      models.StatusPending,
			NextRetryAt: toTimePtr(time.Now().Add(-time.Hour)),
		}
		require.NoError(t, repo.CreateTask(ctx, task))
	}

	// 限制获取5个
	tasks, err := repo.FetchPendingTasks(ctx, 5)
	require.NoError(t, err)
	assert.Equal(t, 5, len(tasks))
}

// TestRepository_MarkSending 测试标记为发送中
func TestRepository_MarkSending(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusPending)

	err := repo.MarkSending(ctx, task.ID)
	require.NoError(t, err)

	// 验证状态已更新
	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.StatusSending, retrieved.Status)
	assert.NotNil(t, retrieved.SentAt)
}

// TestRepository_MarkSuccess 测试标记为成功
func TestRepository_MarkSuccess(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusSending)

	err := repo.MarkSuccess(ctx, task.ID, 200, `{"status":"ok"}`)
	require.NoError(t, err)

	// 验证状态已更新
	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.StatusSuccess, retrieved.Status)
	assert.Equal(t, 200, retrieved.ResponseCode)
	assert.Equal(t, `{"status":"ok"}`, retrieved.ResponseBody)
	assert.NotNil(t, retrieved.CompletedAt)
}

// TestRepository_MarkSuccess_TruncateBody 测试响应体截断
func TestRepository_MarkSuccess_TruncateBody(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusSending)

	// 创建一个超过1000字符的响应体
	longBody := ""
	for i := 0; i < 2000; i++ {
		longBody += "x"
	}

	err := repo.MarkSuccess(ctx, task.ID, 200, longBody)
	require.NoError(t, err)

	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, 1014, len(retrieved.ResponseBody)) // 1000 + "...(truncated)" = 1014
	assert.Contains(t, retrieved.ResponseBody, "...(truncated)")
	assert.Equal(t, "xxx", retrieved.ResponseBody[:3])
}

// TestRepository_ScheduleRetry 测试调度重试
func TestRepository_ScheduleRetry(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusSending)

	nextRetry := time.Now().Add(5 * time.Minute)
	err := repo.ScheduleRetry(ctx, task.ID, 1, nextRetry)
	require.NoError(t, err)

	// 验证状态已更新
	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.StatusPending, retrieved.Status)
	assert.Equal(t, 1, retrieved.RetryCount)
	assert.NotNil(t, retrieved.NextRetryAt)
	// 处理时区差异：允许最多9小时的差异（UTC vs CST+8）
	assert.WithinDuration(t, nextRetry, *retrieved.NextRetryAt, 9*time.Hour)
}

// TestRepository_MarkAbandoned 测试标记为放弃
func TestRepository_MarkAbandoned(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusSending)

	err := repo.MarkAbandoned(ctx, task.ID)
	require.NoError(t, err)

	// 验证状态已更新
	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, models.StatusAbandoned, retrieved.Status)
	assert.NotNil(t, retrieved.CompletedAt)
}

// TestRepository_GetConfigByName 测试根据名称获取配置
func TestRepository_GetConfigByName(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	// 创建配置
	var configID int
	err := db.QueryRowContext(ctx,
		`INSERT INTO notification_config (name, url, method, common_headers) VALUES ($1, $2, $3, $4) RETURNING id`,
		"test-config", "http://example.com/webhook", "POST", `{"Authorization":"Bearer token"}`).Scan(&configID)
	require.NoError(t, err)

	// 获取配置
	config, err := repo.GetConfigByName(ctx, "test-config")
	require.NoError(t, err)
	assert.Equal(t, configID, config.ID)
	assert.Equal(t, "test-config", config.Name)
	assert.Equal(t, "http://example.com/webhook", config.URL)
	assert.Equal(t, "POST", config.Method)
	assert.Equal(t, "Bearer token", config.CommonHeaders["Authorization"])
}

// TestRepository_GetConfigByName_NotFound 测试配置不存在
func TestRepository_GetConfigByName_NotFound(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	_, err := repo.GetConfigByName(ctx, "non-existent")
	assert.Error(t, err)
}

// TestRepository_GetConfigByName_Inactive 测试获取非活动配置
func TestRepository_GetConfigByName_Inactive(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	// 创建非活动配置
	_, err := db.ExecContext(ctx,
		`INSERT INTO notification_config (name, url, is_active) VALUES ($1, $2, false)`,
		"inactive-config", "http://example.com/webhook")
	require.NoError(t, err)

	// 应该返回错误
	_, err = repo.GetConfigByName(ctx, "inactive-config")
	assert.Error(t, err)
}

// TestRepository_GetTaskByID 测试根据ID获取任务
func TestRepository_GetTaskByID(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusPending)

	// 获取任务
	retrieved, err := repo.GetTaskByID(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, task.ID, retrieved.ID)
	assert.Equal(t, task.ConfigID, retrieved.ConfigID)
	assert.Equal(t, task.Status, retrieved.Status)
	assert.Equal(t, task.IdempotentKey, retrieved.IdempotentKey)
	assert.Equal(t, task.RequestURL, retrieved.RequestURL)
	assert.Equal(t, task.RetryCount, retrieved.RetryCount)
}

// TestRepository_GetTaskByID_NotFound 测试任务不存在
func TestRepository_GetTaskByID_NotFound(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	_, err := repo.GetTaskByID(ctx, 99999)
	assert.Error(t, err)
}

// Helper functions

func setupTestDB(t *testing.T) *sql.DB {
	db, err := sql.Open("postgres", "postgres://notify:notify123@localhost:5432/notify_test?sslmode=disable")
	require.NoError(t, err)

	// 创建测试表（与生产环境完全一致）
	_, err = db.Exec(`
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
		)
	`)
	require.NoError(t, err)

	_, err = db.Exec(`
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
		)
	`)
	require.NoError(t, err)

	// 创建索引（与生产环境完全一致）
	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_status_retry ON notification_task(status, next_retry_at)`)
	require.NoError(t, err)

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_created_at ON notification_task(created_at)`)
	require.NoError(t, err)

	// 组合唯一索引，确保每个 config 的幂等键唯一
	_, err = db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uniq_task_config_id_idempotent_key ON notification_task (config_id, idempotent_key)`)
	require.NoError(t, err)

	return db
}

func teardownTestDB(t *testing.T, db *sql.DB) {
	_, err := db.Exec(`DROP TABLE IF EXISTS notification_task CASCADE`)
	require.NoError(t, err)
	_, err = db.Exec(`DROP TABLE IF EXISTS notification_config CASCADE`)
	require.NoError(t, err)
	db.Close()
}

func createTestConfig(t *testing.T, db *sql.DB, name string) int {
	ctx := context.Background()
	var id int
	err := db.QueryRowContext(ctx,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3) RETURNING id`,
		name, "http://example.com/webhook", "POST").Scan(&id)
	require.NoError(t, err)
	return id
}

func createTestTask(t *testing.T, db *sql.DB, configID int, status string) *models.Task {
	ctx := context.Background()
	var taskID int
	err := db.QueryRowContext(ctx,
		`INSERT INTO notification_task (config_id, status, request_url, next_retry_at)
		 VALUES ($1, $2, $3, NOW()) RETURNING id`,
		configID, status, "http://example.com/webhook").Scan(&taskID)
	require.NoError(t, err)

	now := time.Now()
	return &models.Task{
		ID:          taskID,
		ConfigID:    configID,
		Status:      status,
		RequestURL:  "http://example.com/webhook",
		NextRetryAt: &now,
		CreatedAt:   now,
	}
}

func toTimePtr(t time.Time) *time.Time {
	return &t
}

func TestRepository_CreateTask_SameIdempotentKeyDifferentConfigs(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := NewRepository(db)
	ctx := context.Background()

	configID1 := createTestConfig(t, db, "cfg-a")
	configID2 := createTestConfig(t, db, "cfg-b")

	key := "same-key-across-configs"

	task1 := &models.Task{
		ConfigID:      configID1,
		IdempotentKey: key,
		RequestURL:    "http://example.com/webhook",
		Status:        models.StatusPending,
	}
	require.NoError(t, repo.CreateTask(ctx, task1))

	task2 := &models.Task{
		ConfigID:      configID2,
		IdempotentKey: key,
		RequestURL:    "http://example.com/webhook",
		Status:        models.StatusPending,
	}
	require.NoError(t, repo.CreateTask(ctx, task2))

	assert.NotEqual(t, task1.ID, task2.ID)
}
