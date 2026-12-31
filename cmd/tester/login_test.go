package main

import (
	"net/http"
	"testing"
	"time"
)

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		value string
		want  time.Duration
	}{
		{"seconds", "17", 17 * time.Second},
		{"http date", now.Add(23 * time.Second).Format(http.TimeFormat), 23 * time.Second},
		{"bad value default", "later", time.Second},
		{"past date default", now.Add(-time.Second).Format(http.TimeFormat), time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := retryAfter(tc.value, now); got != tc.want {
				t.Fatalf("retryAfter(%q) = %s, want %s", tc.value, got, tc.want)
			}
		})
	}
}
