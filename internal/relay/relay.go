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

// Package relay forwards TCP connections from the cluster network to one guest
// port on a tenant network, which other nodes cannot reach.
package relay

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"
)

const (
	// maxConns bounds memory: a flood of connections waits instead of getting
	// the relay killed together with the sessions already open.
	maxConns    = 512
	dialTimeout = 10 * time.Second
)

// lingerTimeout is how long a client can stay after the guest hung up.
var lingerTimeout = 5 * time.Second

// Parse splits "2222=10.0.0.5:22" into the port to listen on and the guest address.
func Parse(arg string) (port, target string, err error) {
	port, target, _ = strings.Cut(arg, "=")
	if n, perr := strconv.ParseUint(port, 10, 16); perr != nil || n == 0 {
		return "", "", fmt.Errorf("invalid relay %q: want port=ip:port", arg)
	}
	if ap, perr := netip.ParseAddrPort(target); perr != nil || ap.Port() == 0 {
		return "", "", fmt.Errorf("invalid relay %q: want port=ip:port", arg)
	}
	return port, target, nil
}

// Run listens on the port of arg and forwards to its guest until ctx is done.
func Run(ctx context.Context, arg string) error {
	port, target, err := Parse(arg)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return err
	}
	return Serve(ctx, ln.(*net.TCPListener), target)
}

// Serve forwards every connection of ln to target until ctx is done.
func Serve(ctx context.Context, ln *net.TCPListener, target string) error {
	defer context.AfterFunc(ctx, func() { _ = ln.Close() })()
	slots := make(chan struct{}, maxConns)
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		client, err := ln.AcceptTCP()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		go func() {
			defer func() { <-slots }()
			forward(ctx, client, target)
		}()
	}
}

func forward(ctx context.Context, client *net.TCPConn, target string) {
	defer func() { _ = client.Close() }()
	conn, err := (&net.Dialer{Timeout: dialTimeout}).DialContext(ctx, "tcp", target)
	if err != nil {
		logf.FromContext(ctx).Error(err, "Failed to reach the guest", "target", target)
		return
	}
	guest := conn.(*net.TCPConn)
	defer func() { _ = guest.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		pipe(guest, client)
	}()
	pipe(client, guest)
	_ = client.SetReadDeadline(time.Now().Add(lingerTimeout))
	<-done
}

// pipe copies src to dst and passes the end of src on. When dst is gone, it stops
// reading src too, so the other direction ends as well.
func pipe(dst, src *net.TCPConn) {
	_, err := io.Copy(dst, src)
	_ = dst.CloseWrite()
	if err != nil {
		_ = src.Close()
		_ = dst.Close()
	}
}
