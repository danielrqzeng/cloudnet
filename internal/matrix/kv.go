package matrix

import (
	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// KV 保留旧名字，实际接口在 configstore 包。
// 矩阵、动态配置、证书吊销和会话元数据共用这个最小 KV。
type KV = configstore.KV

// NewMemoryKV 创建一个进程内 KV，用于测试和单进程演示。
func NewMemoryKV() *configstore.MemoryKV { return configstore.NewMemoryKV() }
