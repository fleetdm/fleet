package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// InternalBaseURL is never resolved: its clients dial InternalConn.
const InternalBaseURL = "http://fleet.internal"

// InternalConn is an in-memory connection to this server's own API. Requests go
// through the same router, auth and authorization as external ones, without a
// network hop.
type InternalConn struct {
	listener *pipeListener
	srv      *http.Server
	started  atomic.Bool
}

func NewInternalConn() *InternalConn {
	return &InternalConn{listener: newPipeListener()}
}

// Start serves handler over the connection. baseCtx should be the context the
// public server derives requests from (it carries the license).
func (c *InternalConn) Start(baseCtx context.Context, handler http.Handler) {
	c.srv = &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		BaseContext:       func(net.Listener) context.Context { return baseCtx },
	}
	c.started.Store(true)
	go func() { _ = c.srv.Serve(c.listener) }()
}

// Shutdown must run after the public server has drained, since its in-flight
// requests can depend on this connection.
func (c *InternalConn) Shutdown(ctx context.Context) error {
	if !c.started.Load() {
		return nil
	}
	return c.srv.Shutdown(ctx)
}

func (c *InternalConn) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	// Test handlers built without Start would otherwise block until the
	// caller's context ends.
	if !c.started.Load() {
		return nil, errors.New("internal connection to the Fleet API is not started")
	}
	return c.listener.dial(ctx)
}

type pipeListener struct {
	conns     chan net.Conn
	done      chan struct{}
	closeOnce sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{conns: make(chan net.Conn), done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.closeOnce.Do(func() { close(l.done) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

func (l *pipeListener) dial(ctx context.Context) (net.Conn, error) {
	server, client := net.Pipe()
	select {
	case l.conns <- server:
		return client, nil
	case <-ctx.Done():
	case <-l.done:
	}
	_ = server.Close()
	_ = client.Close()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, net.ErrClosed
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "internal" }
