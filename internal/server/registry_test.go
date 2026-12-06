package server

import (
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"

	"natunnel/internal/config"
)

func tcpConnPair(t *testing.T) (net.Conn, net.Conn) {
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
		return c1, c2
	case <-time.After(5 * time.Second):
		t.Fatal("accept timeout")
		return nil, nil
	}
}

func TestRegistryReplaceAndUnregister(t *testing.T) {
	reg := NewRegistry([]config.ClientDef{{ID: "c1", Name: "C1", Token: "0123456789abcdef"}})
	newSession := func() *ClientSession {
		c1, c2 := tcpConnPair(t)
		sess, err := yamux.Client(c1, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = sess.Close()
			_ = c2.Close()
		})
		return NewClientSession(config.ClientDef{ID: "c1", Name: "C1"}, sess, "remote", "0.1.0")
	}
	s1 := newSession()
	if old := reg.Register(s1); old != nil {
		t.Fatal("unexpected old session")
	}
	if _, online := reg.Lookup("c1"); !online {
		t.Fatal("expected online")
	}
	s2 := newSession()
	if old := reg.Register(s2); old != s1 {
		t.Fatal("expected replaced session")
	}
	reg.Unregister(s1)
	if cs, ok := reg.Get("c1"); !ok || cs != s2 {
		t.Fatal("old session unregister removed new session")
	}
	views := reg.List()
	if len(views) != 1 || !views[0].Online {
		t.Fatalf("views = %+v", views)
	}
	reg.Unregister(s2)
	if _, online := reg.Lookup("c1"); online {
		t.Fatal("expected offline")
	}
	views = reg.List()
	if len(views) != 1 || views[0].Online || views[0].LastSeen == nil {
		t.Fatalf("views = %+v", views)
	}
}

func TestRegistryUnknownClient(t *testing.T) {
	reg := NewRegistry(nil)
	if _, ok := reg.Def("nope"); ok {
		t.Fatal("unexpected def")
	}
	if _, ok := reg.Get("nope"); ok {
		t.Fatal("unexpected session")
	}
}
