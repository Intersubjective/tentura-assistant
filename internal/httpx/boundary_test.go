package httpx

import (
	"context"
	"errors"
	"testing"
)

func TestPortsAndSanitizedErrors(t *testing.T) {
	for s, ok := range map[string]bool{"": true, "1": true, "0": false, "65535": true, "65536": false, "abc": false} {
		if ValidPort(s) != ok {
			t.Fatal(s)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	fallback := errors.New("upstream unavailable")
	if SafeError(ctx, fallback) != fallback {
		t.Fatal("lost fallback")
	}
	cancel()
	if SafeError(ctx, fallback) != context.Canceled {
		t.Fatal("lost cancellation")
	}
}
