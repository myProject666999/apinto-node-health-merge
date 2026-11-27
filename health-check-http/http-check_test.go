package health_check_http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eolinker/apinto/discovery"
)

type testNodes struct {
	nodes []discovery.INode
}

func (n *testNodes) Get(ip string, port int) discovery.INode {
	for _, node := range n.nodes {
		if node.IP() == ip && node.Port() == port {
			return node
		}
	}
	return nil
}

func (n *testNodes) All() []discovery.INode {
	return n.nodes
}

func (n *testNodes) SetHealthCheck(isHealthCheck bool) {}

func (n *testNodes) SetHealthPolicy(policy discovery.HealthPolicy) {}

// fakeClock 可手动推进。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func splitAddr(addr string) (string, int) {
	index := strings.LastIndex(addr, ":")
	if index < 0 {
		return addr, 80
	}
	port := 0
	for _, c := range addr[index+1:] {
		port = port*10 + int(c-'0')
	}
	return addr[:index], port
}

func newProbeConfig() Config {
	return Config{
		Protocol:    "http",
		Method:      http.MethodGet,
		URL:         "/health",
		SuccessCode: http.StatusOK,
		Period:      time.Hour,
		Timeout:     time.Second,
	}
}

// TestStaleProbeResultsIgnored 编排两轮探测重叠：旧探测器请求阻塞后更新配置、
// 启动新探测器并停止旧的，再放行旧请求返回 200，其结果不得计入节点。
func TestStaleProbeResultsIgnored(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(entered) })
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ip, port := splitAddr(server.Listener.Addr().String())
	container := discovery.NewAppContainer()
	container.SetHealthCheck(true)
	container.SetHealthPolicy(discovery.HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	})
	node := container.Get(ip, port)

	nodes := &testNodes{nodes: []discovery.INode{node}}

	oldChecker := NewHTTPCheck(newProbeConfig())
	go oldChecker.check(nodes)

	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("old probe never reached the server")
	}

	// 更新配置：启动新探测器并停止旧的（与 HeathCheckHandler.reset 的顺序一致）。
	newChecker := NewHTTPCheck(newProbeConfig())
	go newChecker.check(nodes)
	oldChecker.Stop()

	close(release)

	// 给旧请求足够时间完成并返回 200。
	time.Sleep(100 * time.Millisecond)
	if snap := node.Snapshot(); snap.SuccessCount != 0 || snap.Status != discovery.Running {
		t.Fatalf("stale probe result was counted: status=%v success=%d", snap.Status, snap.SuccessCount)
	}

	waitFor(t, func() bool { return oldChecker.ctx.Err() != nil })
	newChecker.Stop()
}

// TestProbeSuccessRestoresNode 验证新探测器在冷却期结束后两次成功使节点恢复。
func TestProbeSuccessRestoresNode(t *testing.T) {
	var mu sync.Mutex
	healthy := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ok := healthy
		mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ip, port := splitAddr(server.Listener.Addr().String())
	clock := &fakeClock{t: time.Unix(0, 0)}
	container := discovery.NewAppContainer()
	container.SetClock(clock.Now)
	container.SetHealthCheck(true)
	container.SetHealthPolicy(discovery.HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	})
	node := container.Get(ip, port)
	nodes := &testNodes{nodes: []discovery.INode{node}}

	checker := NewHTTPCheck(newProbeConfig())
	defer checker.Stop()

	// 三次探测失败使节点下线。
	for i := 0; i < 3; i++ {
		checker.check(nodes)
		clock.Advance(time.Second)
	}
	if snap := node.Snapshot(); snap.Status != discovery.Down {
		t.Fatalf("expected Down after three probe failures, got %v", snap.Status)
	}

	mu.Lock()
	healthy = true
	mu.Unlock()
	// t=3，仍在冷却期（冷却期到 t=2+30=32s）。
	checker.check(nodes)
	if snap := node.Snapshot(); snap.Status != discovery.Down || snap.SuccessCount != 0 {
		t.Fatalf("success inside cooldown: status=%v success=%d", snap.Status, snap.SuccessCount)
	}

	clock.Advance(29 * time.Second) // t=32，冷却期右端点
	checker.check(nodes)
	if snap := node.Snapshot(); snap.Status != discovery.Down || snap.SuccessCount != 1 {
		t.Fatalf("first success after cooldown: status=%v success=%d", snap.Status, snap.SuccessCount)
	}
	clock.Advance(time.Second) // t=33
	checker.check(nodes)
	if snap := node.Snapshot(); snap.Status != discovery.Running {
		t.Fatalf("second success after cooldown should restore Running, got %v", snap.Status)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met before deadline")
}

// TestSanitizeProbeErrorDropsQuery 探测 URL 的 query 可能带令牌，日志只保留
// scheme、节点地址与路径。
func TestSanitizeProbeErrorDropsQuery(t *testing.T) {
	u, _ := url.Parse("http://127.0.0.1:8080/health?token=secret-token")
	err := &url.Error{Op: "Get", URL: u.String(), Err: errors.New("connection refused")}
	got := sanitizeProbeError(err, "http", "127.0.0.1:8080", "/health?token=secret-token")
	if strings.Contains(got, "secret-token") {
		t.Fatalf("log leaked query token: %s", got)
	}
	if !strings.Contains(got, "http://127.0.0.1:8080/health") {
		t.Fatalf("log lost scheme/node/path: %s", got)
	}
}
