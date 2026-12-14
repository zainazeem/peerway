// A single-use loopback SSH fixture. It accepts only the test key and one
// literal request, with no shell, subprocess, file access or forwarding.
package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"time"

	"golang.org/x/crypto/ssh"
)

func main() {
	if len(os.Args) != 2 {
		log.Fatal("expected a test public key path")
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	allowed, _, _, _, err := ssh.ParseAuthorizedKey(raw)
	if err != nil {
		log.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		log.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == "test" && bytes.Equal(k.Marshal(), allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("unexpected test identity")
	}}
	cfg.AddHostKey(signer)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s %s", l.Addr(), ssh.MarshalAuthorizedKey(signer.PublicKey()))
	c, err := l.Accept()
	l.Close()
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	conn, channels, requests, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()
	go ssh.DiscardRequests(requests)
	for ch := range channels {
		if ch.ChannelType() != "session" {
			ch.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		session, reqs, err := ch.Accept()
		if err != nil {
			log.Fatal(err)
		}
		for req := range reqs {
			var cmd struct{ Command string }
			if req.Type != "exec" || ssh.Unmarshal(req.Payload, &cmd) != nil || cmd.Command != "peerway-test" {
				req.Reply(false, nil)
				continue
			}
			req.Reply(true, nil)
			io.WriteString(session, "SSH through Peerway\n")
			session.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			session.Close()
			break
		}
	}
}
