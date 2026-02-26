package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"api-notify/models"
	"api-notify/repository"

	_ "github.com/lib/pq"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// TestHandler_CreateNotification_Success 测试成功创建通知
func TestHandler_CreateNotification_Success(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)

	// 创建配置
	ctx := context.Background()
	var configID int
	err := db.QueryRowContext(ctx,
		`INSERT INTO notification_config (name, url, method, common_headers) VALUES ($1, $2, $3, $4) RETURNING id`,
		"test-callback", "http://example.com/webhook", "POST", `{"Authorization":"Bearer test-token"}`).
		Scan(&configID)
	require.NoError(t, err)

	// 创建通知请求
	body := map[string]interface{}{
		"config_name":    "test-callback",
		"idempotent_key": "order-123-paid",
		"headers":        map[string]string{"X-Custom": "value"},
		"body":           map[string]interface{}{"user_id": "123", "amount": 100},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	// 验证响应
	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)

	assert.NotEmpty(t, resp["task_id"])
	assert.Equal(t, "pending", resp["status"])
	assert.NotEmpty(t, resp["created_at"])

	taskID := int(resp["task_id"].(float64))

	// 验证数据库中的任务
	task, err := repo.GetTaskByID(ctx, taskID)
	require.NoError(t, err)
	assert.Equal(t, configID, task.ConfigID)
	assert.Equal(t, "order-123-paid", task.IdempotentKey)
	assert.Equal(t, "Bearer test-token", task.RequestHeaders["Authorization"])
	assert.Equal(t, "value", task.RequestHeaders["X-Custom"])
	assert.Equal(t, "123", task.RequestBody["user_id"])
	assert.Equal(t, float64(100), task.RequestBody["amount"])
}

// TestHandler_CreateNotification_Idempotent 测试幂等性
func TestHandler_CreateNotification_Idempotent(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)

	// 创建配置
	ctx := context.Background()
	_, err := db.ExecContext(ctx,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"test-callback", "http://example.com/webhook", "POST")
	require.NoError(t, err)

	body := map[string]interface{}{
		"config_name":    "test-callback",
		"idempotent_key": "duplicate-key",
		"body":           map[string]interface{}{"data": "first"},
	}
	bodyJSON, _ := json.Marshal(body)

	// 第一次请求
	req1 := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router := setupRouter(handler)
	router.ServeHTTP(w1, req1)

	var resp1 map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &resp1)
	firstTaskID := int(resp1["task_id"].(float64))

	// 第二次请求（相同幂等键）
	body["data"] = "second"
	bodyJSON, _ = json.Marshal(body)
	req2 := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)

	var resp2 map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &resp2)
	secondTaskID := int(resp2["task_id"].(float64))

	// 应该返回相同的任务ID
	assert.Equal(t, firstTaskID, secondTaskID)

	// 验证数据库中只有一条记录
	var count int
	err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM notification_task WHERE idempotent_key = 'duplicate-key'").Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

// TestHandler_CreateNotification_MissingConfigName 测试缺少config_name
func TestHandler_CreateNotification_MissingConfigName(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	body := map[string]interface{}{
		"body": map[string]interface{}{"data": "test"},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NotEmpty(t, resp["error"])
}

// TestHandler_CreateNotification_ConfigNotFound 测试配置不存在
func TestHandler_CreateNotification_ConfigNotFound(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	body := map[string]interface{}{
		"config_name": "non-existent-config",
		"body":        map[string]interface{}{"data": "test"},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NotEmpty(t, resp["error"])
	assert.Equal(t, float64(1001), resp["error"].(map[string]interface{})["code"]) // ErrCodeConfigNotFound
}

// TestHandler_CreateNotification_ConfigInactive 测试配置非活动状态
func TestHandler_CreateNotification_ConfigInactive(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)

	// 创建非活动配置
	ctx := context.Background()
	_, err := db.ExecContext(ctx,
		`INSERT INTO notification_config (name, url, is_active) VALUES ($1, $2, false)`,
		"inactive-callback", "http://example.com/webhook")
	require.NoError(t, err)

	body := map[string]interface{}{
		"config_name": "inactive-callback",
		"body":        map[string]interface{}{"data": "test"},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusConflict, w.Code)
}

// TestHandler_CreateNotification_InvalidJSON 测试无效JSON
func TestHandler_CreateNotification_InvalidJSON(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader([]byte("invalid json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandler_CreateNotification_NoBody 测试空请求体
func TestHandler_CreateNotification_NoBody(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	req := httptest.NewRequest("POST", "/notifications", nil)
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandler_CreateNotification_HeadersMerge 测试请求头合并
func TestHandler_CreateNotification_HeadersMerge(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)
	ctx := context.Background()

	// 配置有公共headers
	_, err := db.ExecContext(ctx,
		`INSERT INTO notification_config (name, url, method, common_headers) VALUES ($1, $2, $3, $4)`,
		"test-callback", "http://example.com/webhook", "POST",
		`{"Content-Type":"application/json","Authorization":"Bearer config-token","X-Config":"config-value"}`)
	require.NoError(t, err)

	// 请求提供额外的headers，部分覆盖
	body := map[string]interface{}{
		"config_name": "test-callback",
		"headers":     map[string]string{"Authorization": "Bearer request-token", "X-Request": "request-value"},
		"body":        map[string]interface{}{"data": "test"},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	taskID := int(resp["task_id"].(float64))

	// 验证headers合并
	task, err := repo.GetTaskByID(ctx, taskID)
	require.NoError(t, err)

	// 公共header保留
	assert.Equal(t, "application/json", task.RequestHeaders["Content-Type"])
	assert.Equal(t, "config-value", task.RequestHeaders["X-Config"])

	// 请求header覆盖公共header
	assert.Equal(t, "Bearer request-token", task.RequestHeaders["Authorization"])

	// 请求独有header
	assert.Equal(t, "request-value", task.RequestHeaders["X-Request"])
}

// TestHandler_CreateNotification_NoIdempotentKey 测试无幂等键
func TestHandler_CreateNotification_NoIdempotentKey(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)
	ctx := context.Background()

	_, err := db.ExecContext(ctx,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"test-callback", "http://example.com/webhook", "POST")
	require.NoError(t, err)

	body := map[string]interface{}{
		"config_name": "test-callback",
		"body":        map[string]interface{}{"data": "test"},
	}
	bodyJSON, _ := json.Marshal(body)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	taskID := int(resp["task_id"].(float64))

	task, err := repo.GetTaskByID(ctx, taskID)
	require.NoError(t, err)
	assert.Empty(t, task.IdempotentKey)
}

// TestHandler_GetNotification_Success 测试获取通知成功
func TestHandler_GetNotification_Success(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)

	// 创建配置和任务
	configID := createTestConfig(t, db, "test-config")
	task := createTestTask(t, db, configID, models.StatusSuccess)
	task.ResponseCode = 200
	task.ResponseBody = `{"status":"ok"}`
	updateTask(t, db, task)

	req := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", task.ID), nil)
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp models.Task
	json.Unmarshal(w.Body.Bytes(), &resp)

	assert.Equal(t, task.ID, resp.ID)
	assert.Equal(t, models.StatusSuccess, resp.Status)
	assert.Equal(t, 200, resp.ResponseCode)
	assert.Equal(t, `{"status":"ok"}`, resp.ResponseBody)
}

// TestHandler_GetNotification_NotFound 测试通知不存在
func TestHandler_GetNotification_NotFound(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	req := httptest.NewRequest("GET", "/notifications/99999", nil)
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusNotFound, w.Code)

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)
	assert.NotEmpty(t, resp["error"])
}

// TestHandler_GetNotification_InvalidID 测试无效ID
func TestHandler_GetNotification_InvalidID(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	handler := NewHandler(repository.NewRepository(db))

	req := httptest.NewRequest("GET", "/notifications/invalid", nil)
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// TestHandler_GetNotification_AllStatuses 测试各种状态
func TestHandler_GetNotification_AllStatuses(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)

	configID := createTestConfig(t, db, "test-config")

	statuses := []string{
		models.StatusPending,
		models.StatusSending,
		models.StatusSuccess,
		models.StatusFailed,
		models.StatusAbandoned,
	}

	for _, status := range statuses {
		t.Run(status, func(t *testing.T) {
			task := createTestTask(t, db, configID, status)
			updateTask(t, db, task)

			req := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", task.ID), nil)
			w := httptest.NewRecorder()

			router := setupRouter(handler)
			router.ServeHTTP(w, req)

			assert.Equal(t, http.StatusOK, w.Code)

			var resp models.Task
			json.Unmarshal(w.Body.Bytes(), &resp)
			assert.Equal(t, status, resp.Status)
		})
	}
}

// TestHandler_HealthCheck 测试健康检查
func TestHandler_HealthCheck(t *testing.T) {
	handler := NewHandler(nil)

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()

	router := setupRouter(handler)
	router.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)

	var resp map[string]string
	json.Unmarshal(w.Body.Bytes(), &resp)

	assert.Equal(t, "ok", resp["status"])
	assert.NotEmpty(t, resp["time"])
}

// TestHandler_CreateNotification_DifferentConfigs 测试不同配置
func TestHandler_CreateNotification_DifferentConfigs(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)
	repo := repository.NewRepository(db)
	handler := NewHandler(repo)
	ctx := context.Background()

	// 创建多个配置
	configs := []struct {
		name string
		url  string
	}{
		{"ads-callback", "https://ads.com/webhook"},
		{"crm-callback", "https://crm.com/webhook"},
		{"inventory-callback", "https://inventory.com/webhook"},
	}

	for _, cfg := range configs {
		_, err := db.ExecContext(ctx,
			`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
			cfg.name, cfg.url, "POST")
		require.NoError(t, err)
	}

	taskIDs := make(map[string]int)

	for _, cfg := range configs {
		body := map[string]interface{}{
			"config_name": cfg.name,
			"body":        map[string]interface{}{"source": cfg.name},
		}
		bodyJSON, _ := json.Marshal(body)

		req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()

		router := setupRouter(handler)
		router.ServeHTTP(w, req)

		var resp map[string]interface{}
		json.Unmarshal(w.Body.Bytes(), &resp)
		taskID := int(resp["task_id"].(float64))
		taskIDs[cfg.name] = taskID

		// 验证任务关联到正确的配置
		task, err := repo.GetTaskByID(ctx, taskID)
		require.NoError(t, err)

		var configName string
		err = db.QueryRowContext(ctx,
			`SELECT name FROM notification_config WHERE id = $1`, task.ConfigID).
			Scan(&configName)
		require.NoError(t, err)
		assert.Equal(t, cfg.name, configName)
	}

	// 验证创建了3个不同的任务
	assert.Equal(t, 3, len(taskIDs))

	uniqueIDs := make(map[int]bool)
	for _, id := range taskIDs {
		assert.False(t, uniqueIDs[id], "duplicate task ID")
		uniqueIDs[id] = true
	}
}

// Helper functions

func setupRouter(handler *Handler) *gin.Engine {
	r := gin.New()
	r.POST("/notifications", func(c *gin.Context) {
		handler.CreateNotification(c.Writer, c.Request)
	})
	r.GET("/notifications/:id", func(c *gin.Context) {
		handler.GetNotification(c.Writer, c.Request)
	})
	r.GET("/health", func(c *gin.Context) {
		handler.HealthCheck(c.Writer, c.Request)
	})
	return r
}

func setupTestDB(t *testing.T) *sql.DB {
	db, err := sql.Open("postgres", "postgres://notify:notify123@localhost:5432/notify_test?sslmode=disable")
	require.NoError(t, err)

	// Drop existing tables to ensure fresh schema
	_, err = db.Exec(`DROP TABLE IF EXISTS notification_task CASCADE`)
	require.NoError(t, err)
	_, err = db.Exec(`DROP TABLE IF EXISTS notification_config CASCADE`)
	require.NoError(t, err)

	// 创建测试表
	_, err = db.Exec(`
		CREATE TABLE notification_config (
			id SERIAL PRIMARY KEY,
			name VARCHAR(255) NOT NULL UNIQUE,
			url VARCHAR(2048) NOT NULL,
			method VARCHAR(10) NOT NULL DEFAULT 'POST',
			common_headers JSONB,
			timeout INTEGER DEFAULT 30,
			max_retries INTEGER DEFAULT 10,
			is_active BOOLEAN DEFAULT TRUE,
			created_at TIMESTAMP DEFAULT NOW()
		)
	`)
	require.NoError(t, err)

	_, err = db.Exec(`
		CREATE TABLE notification_task (
			id BIGSERIAL PRIMARY KEY,
			config_id INTEGER REFERENCES notification_config(id),
			status VARCHAR(20) NOT NULL DEFAULT 'pending',
			idempotent_key VARCHAR(255),
			request_url VARCHAR(2048),
			request_headers JSONB,
			request_body JSONB,
			response_code INTEGER,
			response_body TEXT,
			retry_count INTEGER DEFAULT 0,
			next_retry_at TIMESTAMP,
			sent_at TIMESTAMP,
			completed_at TIMESTAMP,
			created_at TIMESTAMP DEFAULT NOW()
		)
	`)
	require.NoError(t, err)

	// 创建索引
	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_status_retry ON notification_task(status, next_retry_at)`)
	require.NoError(t, err)

	_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_task_created_at ON notification_task(created_at)`)
	require.NoError(t, err)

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

	return &models.Task{
		ID:         taskID,
		ConfigID:   configID,
		Status:     status,
		RequestURL: "http://example.com/webhook",
	}
}

func updateTask(t *testing.T, db *sql.DB, task *models.Task) {
	ctx := context.Background()
	_, err := db.ExecContext(ctx,
		`UPDATE notification_task SET response_code = $1, response_body = $2 WHERE id = $3`,
		task.ResponseCode, task.ResponseBody, task.ID)
	require.NoError(t, err)
}
