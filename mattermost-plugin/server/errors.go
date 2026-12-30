package main

import (
	"fmt"
	"net/http"
)

// apiError is an answer a person can act on.
type apiError struct {
	Status int               `json:"-"`
	Code   string            `json:"code"`
	Msg    string            `json:"message"`
	Fields map[string]string `json:"fields,omitempty"`
}

func (e *apiError) Error() string { return e.Msg }

func invalid(field, msg string) error {
	return &apiError{http.StatusUnprocessableEntity, "invalid", msg, map[string]string{field: msg}}
}
func badRequest(f string, a ...any) error {
	return &apiError{Status: http.StatusBadRequest, Code: "bad_request", Msg: fmt.Sprintf(f, a...)}
}
func conflict(f string, a ...any) error {
	return &apiError{Status: http.StatusConflict, Code: "conflict", Msg: fmt.Sprintf(f, a...)}
}
func forbidden(msg string) error {
	return &apiError{Status: http.StatusForbidden, Code: "forbidden", Msg: msg}
}
func notFound(what string) error {
	return &apiError{Status: http.StatusNotFound, Code: "not_found", Msg: what + " was not found, or you do not have access to it."}
}
