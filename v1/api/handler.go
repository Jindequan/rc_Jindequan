package api

import (
	"encoding/json"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"api-notify/errors"
	"api-notify/models"
	"api-notify/repository"

	"github.com/gin-gonic/gin"
)

type Handler struct {
	repo repository.Repository
}

func NewHandler(repo repository.Repository) *Handler {
	return &Handler{repo: repo}
}

type CreateNotificationRequest struct {
	ConfigName    string                 `json:"config_name"`
	IdempotentKey string                 `json:"idempotent_key,omitempty"`
	Headers       map[string]string      `json:"headers,omitempty"`
	Body          map[string]interface{} `json:"body"`
}

func (h *Handler) CreateNotification(w http.ResponseWriter, r *http.Request) {
	var req CreateNotificationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("Invalid request: %v", err)
		WriteError(w, errors.ErrInvalidRequest, http.StatusBadRequest)
		return
	}

	if req.ConfigName == "" {
		log.Printf("Missing config_name")
		WriteError(w, errors.ErrInvalidRequest, http.StatusBadRequest)
		return
	}

	config, err := h.repo.GetConfigByName(r.Context(), req.ConfigName)
	if err != nil {
		if errors.Is(err, errors.ErrConfigNotFound) {
			WriteError(w, err, http.StatusNotFound)
		} else if errors.Is(err, errors.ErrConfigInactive) {
			WriteError(w, err, http.StatusConflict)
		} else {
			WriteError(w, err, http.StatusInternalServerError)
		}
		return
	}

	// Merge headers
	finalHeaders := make(map[string]string)
	for k, v := range config.CommonHeaders {
		finalHeaders[k] = v
	}
	for k, v := range req.Headers {
		finalHeaders[k] = v
	}

	task := &models.Task{
		ConfigID:      config.ID,
		IdempotentKey: req.IdempotentKey,
		RequestURL:    config.URL,
		RequestHeaders: finalHeaders,
		RequestBody:   req.Body,
		Status:        models.StatusPending,
	}

	if err := h.repo.CreateTask(r.Context(), task); err != nil {
		log.Printf("Failed to create task: %v", err)
		WriteError(w, err, http.StatusInternalServerError)
		return
	}

	log.Printf("Task created: id=%d, config=%s, idempotent_key=%s",
		task.ID, config.Name, task.IdempotentKey)

	WriteJSON(w, map[string]interface{}{
		"task_id":    task.ID,
		"status":     task.Status,
		"created_at": task.CreatedAt,
	}, http.StatusOK)
}

func (h *Handler) GetNotification(w http.ResponseWriter, r *http.Request) {
	// Extract ID from URL path (e.g., /notifications/123 -> 123)
	// This works with both Gin and standard library routing
	urlPath := r.URL.Path
	segments := strings.Split(strings.Trim(urlPath, "/"), "/")
	if len(segments) < 2 {
		WriteError(w, errors.ErrInvalidRequest, http.StatusBadRequest)
		return
	}
	idStr := segments[len(segments)-1]

	id, err := strconv.Atoi(idStr)
	if err != nil {
		WriteError(w, errors.ErrInvalidRequest, http.StatusBadRequest)
		return
	}

	task, err := h.repo.GetTaskByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, errors.ErrTaskNotFound) {
			WriteError(w, err, http.StatusNotFound)
		} else {
			WriteError(w, err, http.StatusInternalServerError)
		}
		return
	}

	WriteJSON(w, task, http.StatusOK)
}

func (h *Handler) HealthCheck(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, map[string]string{
		"status": "ok",
		"time":   time.Now().Format(time.RFC3339),
	}, http.StatusOK)
}

// Gin adapters - wrapper functions to use standard library handlers with Gin
func (h *Handler) CreateNotificationGin(c *gin.Context) {
	h.CreateNotification(c.Writer, c.Request)
}

func (h *Handler) GetNotificationGin(c *gin.Context) {
	h.GetNotification(c.Writer, c.Request)
}

func (h *Handler) HealthCheckGin(c *gin.Context) {
	h.HealthCheck(c.Writer, c.Request)
}
