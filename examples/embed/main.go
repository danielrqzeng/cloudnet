package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/danielrqzeng/cloudnet/pkg/embed"
)

func run(args []string) error {
	fs := flag.NewFlagSet("embed", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	proxy := fs.String("proxy", "127.0.0.1:17000", "proxy ingress")
	nodeID := fs.Uint("node", 2, "destination node id")
	port := fs.Uint("port", 9000, "destination service port")
	data := fs.String("data", "hello", "payload to send")
	timeout := fs.Duration("timeout", 10*time.Second, "dial/read timeout")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if *nodeID > 0xffffffff || *port > 0xffff {
		return fmt.Errorf("node or port out of range")
	}
	node, err := embed.New(embed.Config{
		NodeID:       1,
		ProxyIngress: *proxy,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	conn, err := node.DialSession(ctx, uint32(*nodeID), uint16(*port), []string{*proxy})
	if err != nil {
		return err
	}
	defer conn.Close()
	if _, err := conn.Write([]byte(*data)); err != nil {
		return err
	}
	out := make([]byte, len(*data))
	if _, err := io.ReadFull(conn, out); err != nil {
		return err
	}
	fmt.Println(string(out))
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
