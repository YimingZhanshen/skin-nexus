package mailer

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestCancelDuringGreeting(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cfg := Config{Host: "127.0.0.1", Port: ln.Addr().(*net.TCPAddr).Port, From: "test@example.org"}
	result := make(chan error, 1)
	go func() {
		result <- cfg.SendPartContext(ctx, Message{To: "user@example.org", Subject: "test", Text: "test"})
	}()
	ln.(*net.TCPListener).SetDeadline(time.Now().Add(2 * time.Second))
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("SMTP read outlived cancellation")
	}
}
