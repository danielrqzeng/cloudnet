// Package embed 是 CloudNet 应用的 Go SDK。
//
// 该 SDK 是库，但作为 leaf 节点参与 CloudNet 拓扑：它会在到 proxy 的
// 常驻 EdgeLink 上探测，并把自身方向的有向边发布到 etcd（配置
// EtcdEndpoints 或注入 KV 时）。
// Dial/DialSession 通过代理的 internalTraffic 打开数据流；Listen/DialVia
// 通过 EdgeLink 和 endpoint 的 externalTraffic 能力申请入口或出口：
//
//	node, _ := embed.New(embed.Config{
//	    NodeID:         1,             // Dial 的目标节点
//	    SelfNodeID:     200,           // embed 自己的节点 ID
//	    EndpointNodeID: 10,            // 承载 externalTraffic 的 endpoint
//	    ProxyIngress:   "127.0.0.1:18020",
//	    TLSClient:      clientTLS,
//	    EtcdEndpoints:  []string{"127.0.0.1:2379"}, // 或注入 KV
//	    // KV:          etcdKV,       // 可选；发布 topology/matrix/{200}/{proxy}
//	    ProbeInterval:  5 * time.Second,
//	})
//
//	conn, _ := node.Dial(ctx, 2, 9000) // 原始 overlay 流
//	sess, _ := node.DialSession(ctx, 2, 9000, []string{"127.0.0.1:17000"})
//	ln, _ := node.Listen(ctx, "http-80", 80)
//	pc, _ := node.ListenPacket(ctx, "udp-in", 5353)
//	egress, _ := node.DialVia(ctx, "tcp-egress", "203.0.113.10:443", 30000)
//	udp, _ := node.DialPacketVia(ctx, "udp-egress", "203.0.113.10:53", 30001)
package embed
