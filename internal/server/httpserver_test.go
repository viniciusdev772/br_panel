package server

import (
	"net/http"
	"testing"
	"time"
)

// The listener must never run without header/idle limits (slowloris, idle connection hoarding).
func TestNewHTTPServerTimeouts(t *testing.T) {
	hs := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if hs.ReadHeaderTimeout <= 0 || hs.ReadHeaderTimeout > 15*time.Second {
		t.Errorf("ReadHeaderTimeout = %v", hs.ReadHeaderTimeout)
	}
	if hs.IdleTimeout <= 0 || hs.IdleTimeout > 5*time.Minute {
		t.Errorf("IdleTimeout = %v", hs.IdleTimeout)
	}
	if hs.ReadTimeout <= 0 || hs.WriteTimeout <= 0 {
		t.Errorf("Read/WriteTimeout = %v/%v", hs.ReadTimeout, hs.WriteTimeout)
	}
	if hs.MaxHeaderBytes <= 0 || hs.MaxHeaderBytes > 64<<10 {
		t.Errorf("MaxHeaderBytes = %d", hs.MaxHeaderBytes)
	}
}
