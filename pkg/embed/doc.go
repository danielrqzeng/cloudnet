// Package embed 是 CloudNet 应用的 Go SDK。
//
// 该 SDK 是库，而不是独立的网络节点。它通过 Unix 域控制套接字与本地
// 端点代理通信以完成租约/监听，并通过本地代理入口
// 打开数据流：
//
//	node, _ := embed.New(embed.Config{
//	    NodeID:        1,
//	    ProxyIngress:  "127.0.0.1:17000",
//	    ControlSocket: "/run/cloudnet/endpoint.sock",
//	})
//
//	ln, _ := node.Listen(ctx, "tcp", "127.0.0.1:0") // 端点控制 API
//	conn, _ := node.Dial(ctx, 2, 9000)              // 原始 overlay 流
//	sess, _ := node.DialSession(ctx, 2, 9000, []string{"127.0.0.1:17000"})
//
// 控制协议是运行在 UDS 之上的 HTTP/1.1 + JSON，详见
// docs/control-api.md，因此非 Go SDK 也能使用同一套端点代理。
package embed
