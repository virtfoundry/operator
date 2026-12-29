/*
Copyright 2026 The VirtFoundry Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package relay

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	port, target, err := Parse("2222=10.0.0.5:22")
	if err != nil || port != "2222" || target != "10.0.0.5:22" {
		t.Fatalf("got %q %q %v", port, target, err)
	}
	for _, bad := range []string{"", "2222", "2222=", "=10.0.0.5:22", "x=10.0.0.5:22", "2222=10.0.0.5", "2222=host:22", "2222=10.0.0.5:0", "70000=10.0.0.5:22"} {
		if _, _, err := Parse(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func listen(t *testing.T) *net.TCPListener {
	t.Helper()
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func dial(t *testing.T, ln net.Listener) *net.TCPConn {
	t.Helper()
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	return c.(*net.TCPConn)
}

// The guest answers only after the client has finished sending: the end of one
// direction must reach the other side without closing the way back.
func TestServeForwardsBothWaysAndHalfCloses(t *testing.T) {
	guest := listen(t)
	go func() {
		c, err := guest.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		got, _ := io.ReadAll(c)
		_, _ = c.Write(append([]byte("got "), got...))
	}()
	ln := listen(t)
	go func() { _ = Serve(context.Background(), ln, guest.Addr().String()) }()

	c := dial(t, ln)
	if _, err := c.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(c); err != nil || string(got) != "got hello" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// A guest that refuses must cost the client its connection, not the relay.
func TestServeSurvivesUnreachableGuest(t *testing.T) {
	guest := listen(t)
	addr := guest.Addr().String()
	_ = guest.Close()
	ln := listen(t)
	go func() { _ = Serve(context.Background(), ln, addr) }()
	for range 2 {
		if b, err := io.ReadAll(dial(t, ln)); len(b) != 0 || isTimeout(err) {
			t.Fatalf("got %q, %v", b, err)
		}
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestServeStopsWithContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ln := listen(t)
	go func() { done <- Serve(ctx, ln, "127.0.0.1:1") }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still serving")
	}
}

// A client that never hangs up must not keep its slot once the guest is done.
func TestServeDropsClientsAfterTheGuestHangsUp(t *testing.T) {
	old := lingerTimeout
	lingerTimeout = 50 * time.Millisecond
	t.Cleanup(func() { lingerTimeout = old })
	guest := listen(t)
	go func() {
		for {
			c, err := guest.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("bye"))
			_ = c.Close()
		}
	}()
	ln := listen(t)
	go func() { _ = Serve(context.Background(), ln, guest.Addr().String()) }()
	for range maxConns {
		dial(t, ln)
	}
	c := dial(t, ln)
	if b, err := io.ReadAll(c); string(b) != "bye" {
		t.Fatalf("got %q, %v: idle clients hold every slot", b, err)
	}
}

func TestServeStopsWithContextWhenFull(t *testing.T) {
	guest := listen(t)
	go func() { // takes every connection and never answers
		for {
			c, err := guest.Accept()
			if err != nil {
				return
			}
			t.Cleanup(func() { _ = c.Close() })
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ln := listen(t)
	go func() { done <- Serve(ctx, ln, guest.Addr().String()) }()
	for range maxConns + 1 {
		dial(t, ln)
	}
	time.Sleep(200 * time.Millisecond) // let it take every slot
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("still serving")
	}
}
