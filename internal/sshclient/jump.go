package sshclient

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// DialThroughJump opens a dedicated SSH transport for the destination stream.
// The destination name is sent unchanged to the forwarding server.
func DialThroughJump(ctx context.Context, jump Config, verify ssh.HostKeyCallback, endpoint string) (net.Conn, error) {
	raw, err := jump.dial(ctx)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	client, err := handshake(raw, jump, verify)
	if err != nil {
		stop()
		raw.Close()
		return nil, err
	}
	raw.SetDeadline(time.Now().Add(15 * time.Second))
	channel, err := client.Dial("tcp", endpoint)
	if err != nil {
		stop()
		client.Close()
		var openErr *ssh.OpenChannelError
		if errors.As(err, &openErr) && openErr.Reason == ssh.ConnectionFailed {
			// Desktop reconnect treats a target TCP failure as a network error.
			err = &net.OpError{Op: "dial", Net: "tcp", Err: openErr}
		}
		return nil, err
	}
	raw.SetDeadline(time.Time{})

	// SSH channels do not implement deadlines. The pipe gives the target
	// protocol independent read/write deadlines and owns the SSH client.
	local, bridge := net.Pipe()
	closeBridge := sync.OnceFunc(func() {
		bridge.Close()
		client.Close()
		stop()
	})
	go func() {
		io.Copy(bridge, channel)
		closeBridge()
	}()
	go func() {
		io.Copy(channel, bridge)
		closeBridge()
	}()
	return &forwardedConn{Conn: local, closeBridge: closeBridge}, nil
}

type forwardedConn struct {
	net.Conn
	closeBridge func()
}

func (c *forwardedConn) Close() error {
	c.closeBridge()
	return c.Conn.Close()
}
