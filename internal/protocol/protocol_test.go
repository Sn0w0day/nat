package protocol

import (
	"bytes"
	"strings"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	req := &AuthRequest{V: 1, Type: TypeAuth, ClientID: "home-nas", Token: "token-1234567890", ClientVersion: "0.1.0"}
	if err := WriteFrame(&buf, req); err != nil {
		t.Fatal(err)
	}
	var got AuthRequest
	if err := ReadFrame(&buf, &got); err != nil {
		t.Fatal(err)
	}
	if got != *req {
		t.Fatalf("got %+v, want %+v", got, *req)
	}
}

func TestReadFrameTruncated(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, &AuthRequest{V: 1, Type: TypeAuth}); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	var got AuthRequest
	if err := ReadFrame(bytes.NewReader(data[:len(data)-2]), &got); err == nil {
		t.Fatal("expected error for truncated frame")
	}
}

func TestReadFrameOversized(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0xff, 0xff})
	var got AuthRequest
	if err := ReadFrame(&buf, &got); err == nil {
		t.Fatal("expected error for oversized frame")
	}
}

func TestWriteFrameOversized(t *testing.T) {
	huge := strings.Repeat("x", MaxFrameSize)
	if err := WriteFrame(&bytes.Buffer{}, &AuthRequest{ClientID: huge}); err == nil {
		t.Fatal("expected error for oversized payload")
	}
}

func TestReadFrameInvalidJSON(t *testing.T) {
	var buf bytes.Buffer
	payload := []byte("not json")
	buf.Write([]byte{0, byte(len(payload))})
	buf.Write(payload)
	var got AuthRequest
	if err := ReadFrame(&buf, &got); err == nil {
		t.Fatal("expected error for invalid json")
	}
}
