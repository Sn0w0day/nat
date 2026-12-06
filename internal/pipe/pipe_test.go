package pipe

import (
	"bytes"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	ch := make(chan net.Conn, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			ch <- c
		}
	}()
	c1, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	select {
	case c2 := <-ch:
		t.Cleanup(func() {
			c1.Close()
			c2.Close()
		})
		return c1, c2
	case <-time.After(5 * time.Second):
		t.Fatal("accept timeout")
		return nil, nil
	}
}

func TestPipeHalfClose(t *testing.T) {
	visitor, visitorPeer := tcpPair(t)
	target, targetPeer := tcpPair(t)
	var in, out atomic.Uint64
	done := make(chan struct{})
	go func() {
		Pipe(visitor, target, &in, &out)
		close(done)
	}()

	request := []byte("GET / HTTP/1.1\r\n\r\n")
	if _, err := visitorPeer.Write(request); err != nil {
		t.Fatal(err)
	}
	if err := visitorPeer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(targetPeer)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, request) {
		t.Fatalf("target got %q", got)
	}
	response := []byte("HTTP/1.1 200 OK\r\n\r\nhello")
	if _, err := targetPeer.Write(response); err != nil {
		t.Fatal(err)
	}
	if err := targetPeer.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	gotResp, err := io.ReadAll(visitorPeer)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotResp, response) {
		t.Fatalf("visitor got %q", gotResp)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("pipe did not finish after half-close")
	}
	if in.Load() != uint64(len(request)) {
		t.Fatalf("bytesIn = %d, want %d", in.Load(), len(request))
	}
	if out.Load() != uint64(len(response)) {
		t.Fatalf("bytesOut = %d, want %d", out.Load(), len(response))
	}
}

func TestPipeLargeTransfer(t *testing.T) {
	visitor, visitorPeer := tcpPair(t)
	target, targetPeer := tcpPair(t)
	var in, out atomic.Uint64
	go Pipe(visitor, target, &in, &out)

	payload := bytes.Repeat([]byte("0123456789abcdef"), 10*1024*1024/16)
	writeErr := make(chan error, 1)
	go func() {
		_, err := visitorPeer.Write(payload)
		writeErr <- err
	}()
	got := make([]byte, len(payload))
	if _, err := io.ReadFull(targetPeer, got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("payload mismatch")
	}
	if err := <-writeErr; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && in.Load() != uint64(len(payload)) {
		time.Sleep(10 * time.Millisecond)
	}
	if in.Load() != uint64(len(payload)) {
		t.Fatalf("bytesIn = %d, want %d", in.Load(), len(payload))
	}
	_ = visitorPeer.Close()
	_ = targetPeer.Close()
}
