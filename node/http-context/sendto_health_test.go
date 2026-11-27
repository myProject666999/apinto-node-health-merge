package http_context

import (
	"net"
	"testing"
	"time"

	"github.com/eolinker/apinto/discovery"
	"github.com/eolinker/eosc/eocontext"
	"github.com/valyala/fasthttp"
)

type singleNodeBalance struct {
	node eocontext.INode
}

func (b *singleNodeBalance) Select(ctx eocontext.EoContext) (eocontext.INode, int, error) {
	return b.node, 0, nil
}

func (b *singleNodeBalance) Scheme() string { return "http" }

func (b *singleNodeBalance) TimeOut() time.Duration { return time.Second }

func (b *singleNodeBalance) Nodes() []eocontext.INode { return []eocontext.INode{b.node} }

// TestProxyTimeoutFailureCountedOnce 只有一个节点、retry=2 的请求三次尝试
// 全部失败后节点仍为 Running，下一次失败才下线（FailThreshold=4）。
func TestProxyTimeoutFailureCountedOnce(t *testing.T) {
	container := discovery.NewAppContainer()
	container.SetHealthCheck(true)
	container.SetHealthPolicy(discovery.HealthPolicy{
		FailThreshold:    4,
		SuccessThreshold: 1,
	})
	node := container.Get("127.0.0.1", 18080)

	// 上游 scheme 取不受支持的协议，使 ProxyTimeout 不建立连接即返回错误。
	// 转发链路拿到的是 eocontext.INode，经 discovery.Node 转发落到 _BaseNode.Down。
	wrapped := discovery.NewNode(node, nil)
	balance := &singleNodeBalance{node: wrapped}

	fast := &fasthttp.RequestCtx{}
	req := fasthttp.AcquireRequest()
	addr, err := net.ResolveTCPAddr("tcp", "127.0.0.1:9000")
	if err != nil {
		t.Fatal(err)
	}
	fast.Init(req, addr, nil)
	ctx := NewContext(fast, 0)
	ctx.SetBalance(balance)
	ctx.WithValue("retry", 2)

	// 调用方按 retry=2 做三次尝试，每次失败只应计一次。
	for i := 0; i < 3; i++ {
		err := ctx.SendTo("unsupported", wrapped, time.Second)
		if err == nil {
			t.Fatal("expected send failure for unsupported scheme")
		}
	}
	snap := node.Snapshot()
	if snap.Status != discovery.Running || snap.FailCount != 3 {
		t.Fatalf("after 3 attempts: status=%v fail=%d, want Running/3", snap.Status, snap.FailCount)
	}

	// 下一次失败才达到 4 次阈值并下线。
	if err := ctx.SendTo("unsupported", wrapped, time.Second); err == nil {
		t.Fatal("expected send failure")
	}
	if node.Status() != discovery.Down {
		t.Fatalf("after 4th failure status=%v, want Down", node.Status())
	}
}

