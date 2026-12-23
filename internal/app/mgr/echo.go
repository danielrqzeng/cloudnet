package appmgr

import (
	"flag"
	"io"
	"log"
	"net"
	"os"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// runEcho 启动一个把收到的字节原样写回的 TCP 服务，用于 demo 和连通性测试。
func runEcho(args []string) error {
	fs := flag.NewFlagSet(types.CommandEcho, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	listen := fs.String("listen", types.DefaultEchoListen, "TCP listen address")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	log.Printf("echo listening on %s", *listen)
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		go func() {
			defer c.Close()
			_, _ = io.Copy(c, c)
		}()
	}
}
