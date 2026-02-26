package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"api-notify/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWorker_HandleResult_Success 测试成功响应
func TestWorker_HandleResult_Success(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 0}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 200, `{"status":"ok"}`, nil)

	assert.True(t, mockRepo.MarkSuccessCalled)
	assert.Equal(t, 1, mockRepo.LastTaskID)
	assert.Equal(t, 200, mockRepo.LastStatusCode)
	assert.Equal(t, `{"status":"ok"}`, mockRepo.LastResponseBody)
	assert.False(t, mockRepo.MarkAbandonedCalled)
	assert.False(t, mockRepo.ScheduleRetryCalled)
}

// TestWorker_HandleResult_ClientError_NoRetry 测试4xx不重试
func TestWorker_HandleResult_ClientError_NoRetry(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 0}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 400, `{"error":"bad request"}`, nil)

	assert.True(t, mockRepo.MarkAbandonedCalled)
	assert.Equal(t, 1, mockRepo.LastTaskID)
	assert.False(t, mockRepo.ScheduleRetryCalled)
	assert.False(t, mockRepo.MarkSuccessCalled)
}

// TestWorker_HandleResult_ClientError_AllCodes 测试所有4xx
func TestWorker_HandleResult_ClientError_AllCodes(t *testing.T) {
	codes := []int{400, 401, 403, 404, 422}

	for _, code := range codes {
		t.Run(fmt.Sprintf("HTTP_%d", code), func(t *testing.T) {
			mockRepo := NewMockRepository()
			worker := NewWorker(mockRepo, 1)
			ctx := context.Background()

			task := &models.Task{ID: 1, RetryCount: 0}
			config := &models.Config{MaxRetries: 10}

			worker.handleResult(ctx, task, config, code, "", nil)

			assert.True(t, mockRepo.MarkAbandonedCalled, "HTTP %d should be abandoned", code)
			assert.False(t, mockRepo.ScheduleRetryCalled)
		})
	}
}

// TestWorker_HandleResult_RateLimit_Retry 测试429限流重试
func TestWorker_HandleResult_RateLimit_Retry(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 0}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 429, `{"error":"rate limited"}`, nil)

	assert.True(t, mockRepo.ScheduleRetryCalled)
	assert.Equal(t, 1, mockRepo.LastRetryCount)
	assert.False(t, mockRepo.MarkAbandonedCalled)
	assert.False(t, mockRepo.MarkSuccessCalled)
}

// TestWorker_HandleResult_ServerError_Retry 测试5xx重试
func TestWorker_HandleResult_ServerError_Retry(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 0}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 500, `{"error":"internal server error"}`, nil)

	assert.True(t, mockRepo.ScheduleRetryCalled)
	assert.Equal(t, 1, mockRepo.LastRetryCount)
	assert.False(t, mockRepo.MarkAbandonedCalled)
}

// TestWorker_HandleResult_NetworkError_Retry 测试网络错误重试
func TestWorker_HandleResult_NetworkError_Retry(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 0}
	config := &models.Config{MaxRetries: 10}

	networkErr := &testError{msg: "connection refused"}
	worker.handleResult(ctx, task, config, 0, "", networkErr)

	assert.True(t, mockRepo.ScheduleRetryCalled)
	assert.False(t, mockRepo.MarkAbandonedCalled)
}

// TestWorker_HandleResult_MaxRetries_Abandoned 测试达到最大重试次数
func TestWorker_HandleResult_MaxRetries_Abandoned(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 10}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 500, `{"error":"internal server error"}`, nil)

	assert.True(t, mockRepo.MarkAbandonedCalled)
	assert.False(t, mockRepo.ScheduleRetryCalled)
}

// TestWorker_HandleResult_MaxRetries_Exceeded 测试超过最大重试次数
func TestWorker_HandleResult_MaxRetries_Exceeded(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	task := &models.Task{ID: 1, RetryCount: 15}
	config := &models.Config{MaxRetries: 10}

	worker.handleResult(ctx, task, config, 500, `{"error":"internal server error"}`, nil)

	assert.True(t, mockRepo.MarkAbandonedCalled)
}

// TestCalculateBackoff 测试指数退避计算
func TestCalculateBackoff(t *testing.T) {
	tests := []struct {
		name         string
		retryCount   int
		minDelay     time.Duration
		maxDelay     time.Duration
	}{
		{"Retry 0", 0, 1 * time.Minute, 1*time.Minute + time.Second},
		{"Retry 1", 1, 5 * time.Minute, 5*time.Minute + time.Second},
		{"Retry 2", 2, 15 * time.Minute, 15*time.Minute + time.Second},
		{"Retry 3", 3, 30 * time.Minute, 30*time.Minute + time.Second},
		{"Retry 4", 4, 60 * time.Minute, 60*time.Minute + time.Second},
		{"Retry 5", 5, 60 * time.Minute, 60*time.Minute + time.Second},
		{"Retry 10", 10, 60 * time.Minute, 60*time.Minute + time.Second},
		{"Retry 100", 100, 60 * time.Minute, 60*time.Minute + time.Second},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := calculateBackoff(tt.retryCount)
			now := time.Now()
			diff := result.Sub(now)

			// Allow 1 second tolerance for timing issues
			minTolerance := tt.minDelay - time.Second
			maxTolerance := tt.maxDelay + time.Second
			assert.GreaterOrEqual(t, diff, minTolerance, "delay should be at least %v (with 1s tolerance)", tt.minDelay)
			assert.LessOrEqual(t, diff, maxTolerance, "delay should be at most %v (with 1s tolerance)", tt.maxDelay)
		})
	}
}

// TestWorker_SendHTTP_Success 测试HTTP请求成功
func TestWorker_SendHTTP_Success(t *testing.T) {
	// 创建 mock 外部 API
	var receivedBody []byte
	var receivedHeaders http.Header
	var receivedMethod string

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		receivedHeaders = r.Header
		body, _ := io.ReadAll(r.Body)
		receivedBody = body
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer mockServer.Close()

	worker := NewWorker(nil, 1)
	ctx := context.Background()

	config := &models.Config{Method: "POST"}
	task := &models.Task{
		RequestURL: mockServer.URL,
		RequestHeaders: map[string]string{
			"Content-Type":  "application/json",
			"Authorization": "Bearer test-token",
		},
		RequestBody: map[string]interface{}{"user_id": "123", "amount": 100},
	}

	code, body, err := worker.sendHTTP(ctx, config, task)

	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, `{"status":"ok"}`, body)
	assert.Equal(t, "POST", receivedMethod)
	assert.Equal(t, "application/json", receivedHeaders.Get("Content-Type"))
	assert.Equal(t, "Bearer test-token", receivedHeaders.Get("Authorization"))

	var receivedData map[string]interface{}
	json.Unmarshal(receivedBody, &receivedData)
	assert.Equal(t, "123", receivedData["user_id"])
	assert.Equal(t, float64(100), receivedData["amount"])
}

// TestWorker_SendHTTP_Timeout 测试超时
func TestWorker_SendHTTP_Timeout(t *testing.T) {
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(35 * time.Second) // 超过 client timeout
		w.WriteHeader(http.StatusOK)
	}))
	defer mockServer.Close()

	worker := NewWorker(nil, 1)
	ctx := context.Background()

	config := &models.Config{Method: "GET"}
	task := &models.Task{RequestURL: mockServer.URL}

	code, body, err := worker.sendHTTP(ctx, config, task)

	assert.Error(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "", body)
}

// TestWorker_SendHTTP_ConnectionError 测试连接错误
func TestWorker_SendHTTP_ConnectionError(t *testing.T) {
	worker := NewWorker(nil, 1)
	ctx := context.Background()

	config := &models.Config{Method: "GET"}
	task := &models.Task{RequestURL: "http://non-existent-host-12345.com"}

	code, body, err := worker.sendHTTP(ctx, config, task)

	assert.Error(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "", body)
}

// TestWorker_SendHTTP_GetMethod 测试GET请求
func TestWorker_SendHTTP_GetMethod(t *testing.T) {
	var receivedMethod string
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		w.WriteHeader(http.StatusOK)
	}))
	defer mockServer.Close()

	worker := NewWorker(nil, 1)
	ctx := context.Background()

	config := &models.Config{Method: "GET"}
	task := &models.Task{
		RequestURL:    mockServer.URL,
		RequestHeaders: map[string]string{"X-Custom": "value"},
	}

	code, _, err := worker.sendHTTP(ctx, config, task)

	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "GET", receivedMethod)
}

// TestWorker_SendHTTP_PutMethod 测试PUT请求
func TestWorker_SendHTTP_PutMethod(t *testing.T) {
	var receivedMethod string
	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedMethod = r.Method
		w.WriteHeader(http.StatusOK)
	}))
	defer mockServer.Close()

	worker := NewWorker(nil, 1)
	ctx := context.Background()

	config := &models.Config{Method: "PUT"}
	task := &models.Task{
		RequestURL: mockServer.URL,
		RequestBody: map[string]interface{}{"data": "value"},
	}

	code, _, err := worker.sendHTTP(ctx, config, task)

	require.NoError(t, err)
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "PUT", receivedMethod)
}

// TestWorker_ProcessTask 测试完整任务处理流程
func TestWorker_ProcessTask(t *testing.T) {
	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"result":"success"}`))
	}))
	defer mockServer.Close()

	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	// 配置 mock repo
	mockRepo.GetConfigByIDFunc = func(id int) (*models.Config, error) {
		return &models.Config{
			ID:         1,
			URL:        mockServer.URL,
			Method:     "POST",
			MaxRetries: 10,
		}, nil
	}

	task := &models.Task{
		ID:            1,
		ConfigID:      1,
		RequestURL:    mockServer.URL,
		RequestHeaders: map[string]string{"Content-Type": "application/json"},
		RequestBody:   map[string]interface{}{"test": "data"},
		RetryCount:    0,
	}

	worker.processTask(ctx, task)

	// 验证流程 (FetchPendingTasks now handles MarkSending)
	assert.True(t, mockRepo.MarkSuccessCalled)
	assert.Equal(t, int32(1), requestCount.Load())
	assert.Equal(t, http.StatusOK, mockRepo.LastStatusCode)
	assert.Equal(t, `{"result":"success"}`, mockRepo.LastResponseBody)
}

// TestWorker_ProcessTask_ConfigNotFound 测试配置不存在
func TestWorker_ProcessTask_ConfigNotFound(t *testing.T) {
	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	mockRepo.GetConfigByIDFunc = func(id int) (*models.Config, error) {
		return nil, &testError{msg: "config not found"}
	}

	task := &models.Task{ID: 1, ConfigID: 999}

	worker.processTask(ctx, task)

	// FetchPendingTasks now handles MarkSending, so MarkAbandoned is called directly
	assert.True(t, mockRepo.MarkAbandonedCalled)
}

// TestWorker_ProcessTask_RetryFlow 测试重试流程
func TestWorker_ProcessTask_RetryFlow(t *testing.T) {
	var requestCount atomic.Int32

	mockServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count := requestCount.Add(1)
		if count < 3 {
			w.WriteHeader(http.StatusInternalServerError) // 前两次失败
		} else {
			w.WriteHeader(http.StatusOK) // 第三次成功
		}
	}))
	defer mockServer.Close()

	mockRepo := NewMockRepository()
	worker := NewWorker(mockRepo, 1)
	ctx := context.Background()

	mockRepo.GetConfigByIDFunc = func(id int) (*models.Config, error) {
		return &models.Config{
			ID:         1,
			URL:        mockServer.URL,
			Method:     "POST",
			MaxRetries: 10,
		}, nil
	}

	task := &models.Task{
		ID:           1,
		ConfigID:     1,
		RequestURL:   mockServer.URL,
		RequestHeaders: map[string]string{},
		RetryCount:   0,
	}

	// 模拟多次处理
	for i := 0; i < 3; i++ {
		worker.processTask(ctx, task)
	}

	// 前两次应该调度重试，第三次应该成功
	assert.Equal(t, 2, mockRepo.ScheduleRetryCallCount)
	assert.True(t, mockRepo.MarkSuccessCalled)
	assert.Equal(t, int32(3), requestCount.Load())
}

// Mock Repository
type MockRepository struct {
	MarkSuccessCalled     bool
	MarkAbandonedCalled   bool
	ScheduleRetryCalled   bool
	ScheduleRetryCallCount int
	MarkSendingCalled     bool
	LastTaskID            int
	LastStatusCode        int
	LastResponseBody      string
	LastRetryCount        int
	GetConfigByIDFunc     func(id int) (*models.Config, error)
	GetConfigByIDCalled   bool
}

func NewMockRepository() *MockRepository {
	return &MockRepository{}
}

func (m *MockRepository) MarkSuccess(ctx context.Context, taskID int, code int, body string) error {
	m.MarkSuccessCalled = true
	m.LastTaskID = taskID
	m.LastStatusCode = code
	m.LastResponseBody = body
	return nil
}

func (m *MockRepository) MarkAbandoned(ctx context.Context, taskID int) error {
	m.MarkAbandonedCalled = true
	m.LastTaskID = taskID
	return nil
}

func (m *MockRepository) ScheduleRetry(ctx context.Context, taskID int, retryCount int, nextRetry time.Time) error {
	m.ScheduleRetryCalled = true
	m.ScheduleRetryCallCount++
	m.LastTaskID = taskID
	m.LastRetryCount = retryCount
	return nil
}

func (m *MockRepository) MarkSending(ctx context.Context, taskID int) error {
	m.MarkSendingCalled = true
	return nil
}

func (m *MockRepository) GetConfigByID(ctx context.Context, id int) (*models.Config, error) {
	m.GetConfigByIDCalled = true
	if m.GetConfigByIDFunc != nil {
		return m.GetConfigByIDFunc(id)
	}
	return &models.Config{ID: id, MaxRetries: 10}, nil
}

func (m *MockRepository) GetConfigByName(ctx context.Context, name string) (*models.Config, error) {
	return &models.Config{ID: 1, Name: name, MaxRetries: 10}, nil
}

func (m *MockRepository) CreateTask(ctx context.Context, task *models.Task) error {
	task.ID = 1
	return nil
}

func (m *MockRepository) GetTaskByID(ctx context.Context, id int) (*models.Task, error) {
	return &models.Task{ID: id, ConfigID: 1, Status: models.StatusPending}, nil
}

func (m *MockRepository) FetchPendingTasks(ctx context.Context, limit int) ([]*models.Task, error) {
	// FetchPendingTasks now marks tasks as sending atomically
	return []*models.Task{{ID: 1, ConfigID: 1, Status: models.StatusSending}}, nil
}

// Test error type
type testError struct {
	msg string
}

func (e *testError) Error() string {
	return e.msg
}
