package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"api-notify/api"
	"api-notify/repository"
	"api-notify/worker"

	_ "github.com/lib/pq"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestIntegration_E2E_Success 端到端成功流程
func TestIntegration_E2E_Success(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	// 创建 mock 外部 API
	var receivedHeaders atomic.Value
	var receivedBody atomic.Value

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 保存请求信息
		headers := make(map[string]string)
		for k, v := range r.Header {
			if len(v) > 0 {
				headers[k] = v[0]
			}
		}
		receivedHeaders.Store(headers)

		body, _ := io.ReadAll(r.Body)
		receivedBody.Store(string(body))

		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"result":"success","processed":true}`))
	}))
	defer mockServer.Close()

	// 初始化组件
	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)

	// 设置路由
	router := setupTestRouter(repo, w)

	// 创建配置
	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method, common_headers) VALUES ($1, $2, $3, $4)`,
		"test-callback", mockServer.URL, "POST", `{"Content-Type":"application/json","Authorization":"Bearer test-token"}`)
	require.NoError(t, err)

	// 发送通知
	reqBody := map[string]interface{}{
		"config_name":    "test-callback",
		"idempotent_key": "e2e-test-order-123",
		"headers":        map[string]string{"X-Request-ID": "test-123"},
		"body": map[string]interface{}{
			"user_id": 12345,
			"amount":  9999,
			"event":   "payment_success",
		},
	}
	bodyJSON, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req)

	// 验证创建响应
	assert.Equal(t, http.StatusOK, w1.Code)

	var createResp map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &createResp)
	taskID := int(createResp["task_id"].(float64))
	assert.Equal(t, "pending", createResp["status"])

	// 等待 worker 处理
	time.Sleep(2 * time.Second)

	// 查询任务状态
	req2 := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)

	assert.Equal(t, http.StatusOK, w2.Code)

	var task map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &task)

	// 验证最终状态
	assert.Equal(t, "success", task["status"])
	assert.Equal(t, float64(200), task["response_code"])
	assert.Equal(t, `{"result":"success","processed":true}`, task["response_body"])

	// 验证外部 API 收到的请求
	received := receivedBody.Load()
	require.NotNil(t, received)

	var bodyData map[string]interface{}
	json.Unmarshal([]byte(received.(string)), &bodyData)
	assert.Equal(t, float64(12345), bodyData["user_id"])
	assert.Equal(t, float64(9999), bodyData["amount"])
	assert.Equal(t, "payment_success", bodyData["event"])

	headers := receivedHeaders.Load().(map[string]string)
	assert.Equal(t, "Bearer test-token", headers["Authorization"])
	assert.Equal(t, "test-123", headers["X-Request-Id"])
}

// TestIntegration_E2E_RetrySuccess 重试后成功
func TestIntegration_E2E_RetrySuccess(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := requestCount.Add(1)
		if count < 3 {
			w.WriteHeader(http.StatusInternalServerError)
		} else {
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"result":"success"}`))
		}
	}))
	defer mockServer.Close()

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"flaky-callback", mockServer.URL, "POST")
	require.NoError(t, err)

	reqBody := map[string]interface{}{
		"config_name":    "flaky-callback",
		"idempotent_key": "retry-test-123",
		"body":           map[string]interface{}{"test": "data"},
	}
	bodyJSON, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req)

	var createResp map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &createResp)
	taskID := int(createResp["task_id"].(float64))

	// 等待重试和最终成功
	for i := 0; i < 30; i++ {
		time.Sleep(1 * time.Second)

		req2 := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
		w2 := httptest.NewRecorder()
		router.ServeHTTP(w2, req2)

		var task map[string]interface{}
		json.Unmarshal(w2.Body.Bytes(), &task)

		if task["status"] == "success" {
			assert.Equal(t, float64(2), task["retry_count"])
			assert.Equal(t, int32(3), requestCount.Load())
			return
		}
	}

	t.Fatal("Task did not complete within timeout")
}

// TestIntegration_E2E_ClientError_NoRetry 4xx不重试
func TestIntegration_E2E_ClientError_NoRetry(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer mockServer.Close()

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"bad-request-callback", mockServer.URL, "POST")
	require.NoError(t, err)

	reqBody := map[string]interface{}{
		"config_name":    "bad-request-callback",
		"idempotent_key": "client-error-test",
		"body":           map[string]interface{}{"test": "data"},
	}
	bodyJSON, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req)

	var createResp map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &createResp)
	taskID := int(createResp["task_id"].(float64))

	time.Sleep(2 * time.Second)

	req2 := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)

	var task map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &task)

	assert.Equal(t, "abandoned", task["status"])
	assert.Equal(t, float64(400), task["response_code"])
	assert.Equal(t, int32(1), requestCount.Load()) // 只调用一次
}

// TestIntegration_E2E_MaxRetries 达到最大重试次数
func TestIntegration_E2E_MaxRetries(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer mockServer.Close()

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method, max_retries) VALUES ($1, $2, $3, $4)`,
		"always-fail-callback", mockServer.URL, "POST", 3)
	require.NoError(t, err)

	reqBody := map[string]interface{}{
		"config_name":    "always-fail-callback",
		"idempotent_key": "max-retry-test",
		"body":           map[string]interface{}{"test": "data"},
	}
	bodyJSON, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req)

	var createResp map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &createResp)
	taskID := int(createResp["task_id"].(float64))

	// 等待所有重试完成（最多60秒）
	for i := 0; i < 60; i++ {
		time.Sleep(1 * time.Second)

		req2 := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
		w2 := httptest.NewRecorder()
		router.ServeHTTP(w2, req2)

		var task map[string]interface{}
		json.Unmarshal(w2.Body.Bytes(), &task)

		if task["status"] == "abandoned" {
			assert.Equal(t, int32(4), requestCount.Load()) // 1次初始 + 3次重试
			assert.Equal(t, float64(3), task["retry_count"])
			return
		}
	}

	t.Fatal("Task did not reach abandoned status within timeout")
}

// TestIntegration_E2E_NetworkError 网络错误重试
func TestIntegration_E2E_NetworkError(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	// 使用一个不可访问的URL
	invalidURL := "http://non-existent-host-99999.example.com/webhook"

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"network-error-callback", invalidURL, "POST")
	require.NoError(t, err)

	reqBody := map[string]interface{}{
		"config_name":    "network-error-callback",
		"idempotent_key": "network-error-test",
		"body":           map[string]interface{}{"test": "data"},
	}
	bodyJSON, _ := json.Marshal(reqBody)

	req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
	req.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	router.ServeHTTP(w1, req)

	var createResp map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &createResp)
	taskID := int(createResp["task_id"].(float64))

	time.Sleep(2 * time.Second)

	req2 := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)

	var task map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &task)

	// 应该在重试中
	assert.Contains(t, []string{"pending", "sending"}, task["status"])
	assert.Equal(t, float64(1), task["retry_count"])
}

// TestIntegration_E2E_IdempotentKey 幂等键生效
func TestIntegration_E2E_IdempotentKey(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer mockServer.Close()

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 10)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"idempotent-callback", mockServer.URL, "POST")
	require.NoError(t, err)

	var firstTaskID int
	// 发送相同幂等键的请求3次
	for i := 0; i < 3; i++ {
		reqBody := map[string]interface{}{
			"config_name":    "idempotent-callback",
			"idempotent_key": "same-business-event-123",
			"body":           map[string]interface{}{"attempt": i},
		}
		bodyJSON, _ := json.Marshal(reqBody)

		req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
		req.Header.Set("Content-Type", "application/json")
		w1 := httptest.NewRecorder()
		router.ServeHTTP(w1, req)

		var resp map[string]interface{}
		json.Unmarshal(w1.Body.Bytes(), &resp)
		taskID := int(resp["task_id"].(float64))

		if i == 0 {
			firstTaskID = taskID
		} else {
			assert.Equal(t, firstTaskID, taskID)
		}
	}

	time.Sleep(2 * time.Second)

	// 验证外部API只被调用一次
	assert.Equal(t, int32(1), requestCount.Load())

	// 验证数据库只有一条记录
	var count int
	err = db.QueryRowContext(context.Background(),
		"SELECT COUNT(*) FROM notification_task WHERE idempotent_key = 'same-business-event-123'").
		Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count)
}

// TestIntegration_E2E_ConcurrentTasks 并发任务处理
func TestIntegration_E2E_ConcurrentTasks(t *testing.T) {
	db := setupTestDB(t)
	defer teardownTestDB(t, db)

	var processedCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		processedCount.Add(1)
		time.Sleep(50 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer mockServer.Close()

	repo := repository.NewRepository(db)
	w := worker.NewWorker(repo, 50) // 高并发
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go w.Start(ctx)
	router := setupTestRouter(repo, w)

	ctxBg := context.Background()
	_, err := db.ExecContext(ctxBg,
		`INSERT INTO notification_config (name, url, method) VALUES ($1, $2, $3)`,
		"concurrent-callback", mockServer.URL, "POST")
	require.NoError(t, err)

	// 并发创建20个任务
	taskIDs := make([]int, 20)
	for i := 0; i < 20; i++ {
		reqBody := map[string]interface{}{
			"config_name":    "concurrent-callback",
			"idempotent_key": fmt.Sprintf("concurrent-task-%d", i),
			"body":           map[string]interface{}{"index": i},
		}
		bodyJSON, _ := json.Marshal(reqBody)

		req := httptest.NewRequest("POST", "/notifications", bytes.NewReader(bodyJSON))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)

		var resp map[string]interface{}
		json.Unmarshal(w.Body.Bytes(), &resp)
		taskIDs[i] = int(resp["task_id"].(float64))
	}

	// 等待所有任务完成
	for i := 0; i < 30; i++ {
		time.Sleep(1 * time.Second)

		allSuccess := true
		for _, taskID := range taskIDs {
			req := httptest.NewRequest("GET", fmt.Sprintf("/notifications/%d", taskID), nil)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)

			var task map[string]interface{}
			json.Unmarshal(w.Body.Bytes(), &task)

			if task["status"] != "success" {
				allSuccess = false
				break
			}
		}

		if allSuccess {
			assert.Equal(t, int32(20), processedCount.Load())
			return
		}
	}

	t.Fatal("Not all tasks completed within timeout")
}

// Helper functions

func setupTestDB(t *testing.T) *sql.DB {
	db, err := sql.Open("postgres", "postgres://notify:notify123@localhost:5432/notify_test?sslmode=disable")
	require.NoError(t, err)

	// Drop existing tables to ensure fresh schema
	_, err = db.Exec(`DROP TABLE IF EXISTS notification_task CASCADE`)
	require.NoError(t, err)
	_, err = db.Exec(`DROP TABLE IF EXISTS notification_config CASCADE`)
	require.NoError(t, err)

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

func setupTestRouter(repo repository.Repository, w *worker.Worker) *gin.Engine {
	// 导入实际的 handler
	handler := api.NewHandler(repo)

	r := gin.New()
	r.POST("/notifications", handler.CreateNotificationGin)
	r.GET("/notifications/:id", handler.GetNotificationGin)
	r.GET("/health", handler.HealthCheckGin)

	return r
}
