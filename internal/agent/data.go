package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"
)

type tunnel interface {
	TCP(string) (net.Conn, error)
}

func echo(client tunnel, size int64) error {
	stream, err := client.TCP(syntheticTarget)
	if err != nil {
		return fmt.Errorf("TCP application stream: %w", err)
	}
	defer stream.Close()
	if err = stream.SetDeadline(time.Now().Add(5 * time.Minute)); err != nil {
		return err
	}
	sent, received := sha256.New(), sha256.New()
	written := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := io.CopyN(io.MultiWriter(stream, sent), rand.Reader, size)
		if err != nil {
			stream.Close()
		}
		written <- err
	}()
	if _, err = io.CopyN(received, stream, size); err != nil {
		return fmt.Errorf("echo read: %w", err)
	}
	if err = <-written; err != nil {
		return fmt.Errorf("echo write: %w", err)
	}
	if !bytes.Equal(sent.Sum(nil), received.Sum(nil)) {
		return errors.New("echo digest mismatch")
	}
	elapsed := time.Since(start)
	fmt.Printf("Verified %d bytes in %s (%.2f MiB/s echoed)\n", size, elapsed.Round(time.Microsecond), float64(size)/1048576/elapsed.Seconds())
	return nil
}

func forward(ctx context.Context, client tunnel, address string) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil || ap.Addr() != netip.MustParseAddr("127.0.0.1") {
		return errors.New("--listen requires 127.0.0.1:PORT")
	}
	l, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	defer l.Close()
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	fmt.Println("Listening on", l.Addr())
	for {
		local, err := l.Accept()
		if err != nil {
			return err
		}
		go func() {
			if err := pipeStream(ctx, local, client); err != nil {
				fmt.Println("Forward failed:", err)
			}
		}()
	}
}
