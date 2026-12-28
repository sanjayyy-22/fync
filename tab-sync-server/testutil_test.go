package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func newTLSFreeServer(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s
}