package api

import (
	"encoding/json"
	"net/http"

	"api-notify/errors"
)

type ErrorResponse struct {
	Error struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Details string `json:"details,omitempty"`
	} `json:"error"`
}

func WriteError(w http.ResponseWriter, err error, status int) {
	var code int
	var message string

	if appErr, ok := errors.As(err); ok {
		code = int(appErr.Code)
		message = appErr.Message
	} else {
		code = 5000
		message = "internal error"
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	resp := ErrorResponse{
		Error: struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Details string `json:"details,omitempty"`
		}{
			Code:    code,
			Message: message,
			Details: func() string {
				if err != nil {
					return err.Error()
				}
				return ""
			}(),
		},
	}
	json.NewEncoder(w).Encode(resp)
}

func WriteJSON(w http.ResponseWriter, data interface{}, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}
