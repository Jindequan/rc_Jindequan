package worker

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync/atomic"
	"time"

	"api-notify/models"
	"api-notify/repository"
)

type Worker struct {
	repo       repository.Repository
	httpClient *http.Client
	sema       chan struct{}
	running    atomic.Bool
}

func NewWorker(repo repository.Repository, maxConcurrency int) *Worker {
	return &Worker{
		repo: repo,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     &tls.Config{InsecureSkipVerify: false},
				MaxIdleConns:        100,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		},
		sema: make(chan struct{}, maxConcurrency),
	}
}

func (w *Worker) Start(ctx context.Context) {
	w.running.Store(true)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	log.Printf("Worker started, scanning every 10s")

	for w.running.Load() {
		select {
		case <-ctx.Done():
			log.Printf("Worker stopping...")
			return
		case <-ticker.C:
			w.processBatch(ctx)
		}
	}
}

func (w *Worker) Stop() {
	w.running.Store(false)
	log.Printf("Worker stopped")
}

func (w *Worker) processBatch(ctx context.Context) {
	tasks, err := w.repo.FetchPendingTasks(ctx, 100)
	if err != nil {
		log.Printf("Error fetching tasks: %v", err)
		return
	}

	if len(tasks) == 0 {
		return
	}

	log.Printf("Processing %d tasks", len(tasks))

	for _, task := range tasks {
		w.sema <- struct{}{}
		go func(t *models.Task) {
			defer func() { <-w.sema }()
			w.processTask(ctx, t)
		}(task)
	}
}

func (w *Worker) processTask(ctx context.Context, task *models.Task) {
	// FetchPendingTasks already marked the task as sending
	config, err := w.repo.GetConfigByID(ctx, task.ConfigID)
	if err != nil {
		log.Printf("[Task:%d] Config not found, marking abandoned: %v", task.ID, err)
		w.repo.MarkAbandoned(ctx, task.ID)
		return
	}

	code, body, err := w.sendHTTP(ctx, config, task)
	w.handleResult(ctx, task, config, code, body, err)
}

func (w *Worker) sendHTTP(ctx context.Context, config *models.Config, task *models.Task) (int, string, error) {
	var bodyReader io.Reader
	if task.RequestBody != nil {
		bodyJSON, _ := json.Marshal(task.RequestBody)
		bodyReader = bytes.NewReader(bodyJSON)
	}

	req, err := http.NewRequestWithContext(ctx, config.Method, task.RequestURL, bodyReader)
	if err != nil {
		return 0, "", err
	}

	for k, v := range task.RequestHeaders {
		req.Header.Set(k, v)
	}

	resp, err := w.httpClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(respBody), nil
}

func (w *Worker) handleResult(ctx context.Context, task *models.Task, config *models.Config, code int, body string, err error) {
	if err == nil && code >= 200 && code < 300 {
		if err := w.repo.MarkSuccess(ctx, task.ID, code, body); err != nil {
			log.Printf("[Task:%d] Error marking success: %v", task.ID, err)
		} else {
			log.Printf("[Task:%d] Success: %d", task.ID, code)
		}
		return
	}

	// 4xx client error (except 429)
	if code >= 400 && code < 500 && code != 429 {
		if err := w.repo.MarkAbandoned(ctx, task.ID); err != nil {
			log.Printf("[Task:%d] Error marking abandoned: %v", task.ID, err)
		} else {
			log.Printf("[Task:%d] Client error %d, abandoned", task.ID, code)
		}
		return
	}

	// Check max retries
	if task.RetryCount >= config.MaxRetries {
		if err := w.repo.MarkAbandoned(ctx, task.ID); err != nil {
			log.Printf("[Task:%d] Error marking abandoned: %v", task.ID, err)
		} else {
			log.Printf("[Task:%d] Max retries (%d) reached, abandoned", task.ID, task.RetryCount)
		}
		return
	}

	nextRetry := calculateBackoff(task.RetryCount)
	if err := w.repo.ScheduleRetry(ctx, task.ID, task.RetryCount+1, nextRetry); err != nil {
		log.Printf("[Task:%d] Error scheduling retry: %v", task.ID, err)
	} else {
		log.Printf("[Task:%d] Will retry in %v (attempt %d/%d)", task.ID,
			nextRetry.Sub(time.Now()), task.RetryCount+1, config.MaxRetries)
	}
}

// Exponential backoff: 1m → 5m → 15m → 30m → 60m
func calculateBackoff(retryCount int) time.Time {
	delays := []time.Duration{1, 5, 15, 30, 60}
	index := min(retryCount, len(delays)-1)
	return time.Now().Add(time.Minute * delays[index])
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
