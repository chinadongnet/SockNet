// Command mocksocks5 runs a local SOCKS5 server for manual end-to-end testing of
// SockNet's HTTP proxy. It optionally requires username/password auth.
//
// Usage:
//
//	go run ./cmd/mocksocks5 --port 1080 --user u --pass p
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"

	socks5 "github.com/things-go/go-socks5"
)

func main() {
	port := flag.Int("port", 1080, "listen port")
	host := flag.String("host", "127.0.0.1", "listen host")
	user := flag.String("user", "", "require this username (enables auth if set)")
	pass := flag.String("pass", "", "require this password")
	flag.Parse()

	var opts []socks5.Option
	opts = append(opts, socks5.WithLogger(socks5.NewLogger(log.New(os.Stdout, "socks5: ", log.LstdFlags))))
	if *user != "" || *pass != "" {
		opts = append(opts, socks5.WithCredential(socks5.StaticCredentials{*user: *pass}))
		log.Printf("auth enabled for user %q", *user)
	}

	srv := socks5.NewServer(opts...)
	addr := net.JoinHostPort(*host, fmt.Sprintf("%d", *port))
	log.Printf("mock SOCKS5 listening on %s", addr)
	if err := srv.ListenAndServe("tcp", addr); err != nil {
		log.Fatalf("serve: %v", err)
	}
}
