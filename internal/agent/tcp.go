package agent

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
)

// Hysteria closes a TCP stream when either direction finishes. Negotiate
// directional EOF inside the encrypted stream so a caller can CloseWrite
// and still receive a response. A zero length marks FIN in that direction.
const tcpFrameVersion = "fin-v1"
const maxTCPFrame = 32 * 1024

type framedTunnel struct{ tunnel }

func (t framedTunnel) TCP(addr string) (net.Conn, error) {
	c, err := t.tunnel.TCP(addr)
	if err != nil || addr != syntheticTarget {
		return c, err
	}
	return &frameConn{Conn: c}, nil
}

type frameConn struct {
	net.Conn
	reader, writer    sync.Mutex
	remaining         int
	readEOF, wroteEOF bool
}

func (c *frameConn) Read(p []byte) (int, error) {
	c.reader.Lock()
	defer c.reader.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if c.readEOF {
		return 0, io.EOF
	}
	if c.remaining == 0 {
		var header [2]byte
		if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return 0, err
		}
		c.remaining = int(binary.BigEndian.Uint16(header[:]))
		if c.remaining > maxTCPFrame {
			return 0, errors.New("invalid TCP frame length")
		}
		if c.remaining == 0 {
			c.readEOF = true
			return 0, io.EOF
		}
	}
	n, err := c.Conn.Read(p[:min(c.remaining, len(p))])
	c.remaining -= n
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return n, err
}

func (c *frameConn) Write(p []byte) (int, error) {
	c.writer.Lock()
	defer c.writer.Unlock()
	if c.wroteEOF {
		return 0, net.ErrClosed
	}
	written := 0
	for len(p) > 0 {
		size := min(maxTCPFrame, len(p))
		var header [2]byte
		binary.BigEndian.PutUint16(header[:], uint16(size))
		if _, err := c.Conn.Write(header[:]); err != nil {
			return written, err
		}
		n, err := c.Conn.Write(p[:size])
		written += n
		if err != nil {
			return written, err
		}
		if n != size {
			return written, io.ErrShortWrite
		}
		p = p[size:]
	}
	return written, nil
}

func (c *frameConn) CloseWrite() error {
	c.writer.Lock()
	defer c.writer.Unlock()
	if c.wroteEOF {
		return nil
	}
	c.wroteEOF = true
	_, err := c.Conn.Write([]byte{0, 0})
	return err
}

type halfConn interface {
	net.Conn
	CloseWrite() error
}

// Both directions must finish normally. A reset or a canceled session
// terminates both pumps, without disturbing other streams on the share.
func relayTCP(ctx context.Context, a, b halfConn) {
	closeBoth := func() { a.Close(); b.Close() }
	stop := context.AfterFunc(ctx, closeBoth)
	defer stop()
	defer closeBoth()
	done := make(chan error, 2)
	pump := func(dst, src halfConn) {
		_, err := io.Copy(dst, src)
		if err == nil {
			err = dst.CloseWrite()
		}
		done <- err
	}
	go pump(a, b)
	go pump(b, a)
	if err := <-done; err != nil {
		closeBoth()
	}
	<-done
}

// The server library owns Close on the returned connection. Tie the target
// to that lifetime even if one of its directions has already ended.
type targetStream struct {
	net.Conn
	target *net.TCPConn
}

func (s *targetStream) Close() error {
	s.target.Close()
	return s.Conn.Close()
}

func framedTarget(target *net.TCPConn) net.Conn {
	raw, wire := net.Pipe()
	go relayTCP(context.Background(), target, &frameConn{Conn: wire})
	return &targetStream{raw, target}
}
