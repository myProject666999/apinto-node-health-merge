package discovery

import (
	"sync"
	"testing"
	"time"
)

// fakeClock 是可手动推进的假时钟。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Unix(0, 0)}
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

func (c *fakeClock) Clock() Clock {
	return c.Now
}

func TestNodeHealthThresholdAndCooldown(t *testing.T) {
	clock := newFakeClock()
	h := NewNodeHealth("127.0.0.1:8080", HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	}, clock.Clock())

	// 第 0、1 秒各一次被动失败，仍未下线。
	h.PassiveFail()
	clock.Advance(time.Second)
	h.PassiveFail()
	clock.Advance(time.Second)
	if got := h.Status(); got != Running {
		t.Fatalf("after 2 passive failures status = %v, want Running", got)
	}

	// 第 2 秒一次探测失败，达到阈值，下线，冷却期到第 32 秒。
	h.ProbeFail()
	snap := h.Snapshot()
	if snap.Status != Down {
		t.Fatalf("status after threshold = %v, want Down", snap.Status)
	}
	if snap.EjectEnd.Sub(snap.DownAt) != 30*time.Second {
		t.Fatalf("eject window = %v, want 30s", snap.EjectEnd.Sub(snap.DownAt))
	}

	// 冷却期内探测成功既不恢复也不计数。
	clock.Advance(8 * time.Second) // t=10
	h.ProbeSuccess()
	snap = h.Snapshot()
	if snap.Status != Down || snap.SuccessCount != 0 {
		t.Fatalf("t=10 cooldown success: status=%v success=%d, want Down/0", snap.Status, snap.SuccessCount)
	}
	clock.Advance(10 * time.Second) // t=20
	h.ProbeSuccess()
	snap = h.Snapshot()
	if snap.Status != Down || snap.SuccessCount != 0 {
		t.Fatalf("t=20 cooldown success: status=%v success=%d, want Down/0", snap.Status, snap.SuccessCount)
	}

	// 第 32 秒为冷却期右端点（左闭右开），成功开始计数但仍不恢复。
	clock.Advance(12 * time.Second) // t=32
	h.ProbeSuccess()
	snap = h.Snapshot()
	if snap.Status != Down || snap.SuccessCount != 1 {
		t.Fatalf("t=32 success: status=%v success=%d, want Down/1", snap.Status, snap.SuccessCount)
	}

	// 第 33 秒第二次成功，恢复。
	clock.Advance(time.Second) // t=33
	h.ProbeSuccess()
	snap = h.Snapshot()
	if snap.Status != Running || snap.FailCount != 0 || snap.SuccessCount != 0 {
		t.Fatalf("t=33 success: status=%v fail=%d success=%d, want Running/0/0", snap.Status, snap.FailCount, snap.SuccessCount)
	}
}

func TestNodeHealthPassiveFailureResetsSuccessWithinCooldown(t *testing.T) {
	clock := newFakeClock()
	h := NewNodeHealth("127.0.0.1:8080", HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	}, clock.Clock())

	h.PassiveFail()
	clock.Advance(time.Second)
	h.PassiveFail()
	clock.Advance(time.Second)
	h.ProbeFail()
	if h.Status() != Down {
		t.Fatalf("expected Down after 3 failures")
	}

	clock.Advance(30 * time.Second) // t=32
	h.ProbeSuccess()
	if snap := h.Snapshot(); snap.SuccessCount != 1 || snap.Status != Down {
		t.Fatalf("t=32: success=%d status=%v, want 1/Down", snap.SuccessCount, snap.Status)
	}

	// 下线后到达的被动失败只清空成功计数，不推迟冷却期结束时刻。
	clock.Advance(time.Second) // t=33
	h.PassiveFail()
	snap := h.Snapshot()
	if snap.SuccessCount != 0 || snap.Status != Down {
		t.Fatalf("t=33 passive failure: success=%d status=%v, want 0/Down", snap.SuccessCount, snap.Status)
	}
	if snap.EjectEnd.Sub(snap.DownAt) != 30*time.Second {
		t.Fatalf("eject window moved to %v", snap.EjectEnd.Sub(snap.DownAt))
	}

	clock.Advance(time.Second) // t=34
	h.ProbeSuccess()
	if snap := h.Snapshot(); snap.SuccessCount != 1 || snap.Status != Down {
		t.Fatalf("t=34: success=%d status=%v, want 1/Down", snap.SuccessCount, snap.Status)
	}
	clock.Advance(time.Second) // t=35
	h.ProbeSuccess()
	if h.Status() != Running {
		t.Fatalf("expected Running at t=35")
	}
}

func TestNodeHealthProbeSuccessResetsFailCountWhileRunning(t *testing.T) {
	clock := newFakeClock()
	h := NewNodeHealth("127.0.0.1:8080", HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	}, clock.Clock())

	h.PassiveFail() // t=0
	clock.Advance(time.Second)
	h.PassiveFail() // t=1
	clock.Advance(4 * time.Second)
	h.ProbeSuccess() // t=5, 清零失败计数
	if snap := h.Snapshot(); snap.Status != Running || snap.FailCount != 0 {
		t.Fatalf("t=5: status=%v fail=%d, want Running/0", snap.Status, snap.FailCount)
	}

	clock.Advance(time.Second)
	h.PassiveFail() // t=6
	clock.Advance(time.Second)
	h.PassiveFail() // t=7
	if h.Status() != Running {
		t.Fatalf("t=7 should still be Running")
	}
	clock.Advance(time.Second)
	h.PassiveFail() // t=8, 第三次连续失败
	if h.Status() != Down {
		t.Fatalf("t=8 should be Down")
	}
}

// TestNodeHealthFenceAtSameInstant 用栅栏让第三次被动失败与一次探测成功
// 在同一假时钟时刻先后到达。
func TestNodeHealthFenceAtSameInstant(t *testing.T) {
	// 先失败后成功：节点 Down，冷却期从该时刻起算。
	failFirst := NewNodeHealth("a", HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	}, func() time.Time { return time.Unix(100, 0) })
	failFirst.PassiveFail()
	failFirst.PassiveFail()
	failFirst.PassiveFail()
	failFirst.ProbeSuccess()
	if snap := failFirst.Snapshot(); snap.Status != Down {
		t.Fatalf("fail-then-success: status=%v, want Down", snap.Status)
	} else if snap.EjectEnd.Sub(snap.DownAt) != 30*time.Second {
		t.Fatalf("fail-then-success: eject window=%v", snap.EjectEnd.Sub(snap.DownAt))
	}

	// 先成功后失败：失败计数为 1，节点仍为 Running。
	successFirst := NewNodeHealth("b", HealthPolicy{
		FailThreshold:    3,
		SuccessThreshold: 2,
		EjectDuration:    30 * time.Second,
	}, func() time.Time { return time.Unix(100, 0) })
	successFirst.PassiveFail()
	successFirst.PassiveFail()
	successFirst.ProbeSuccess()
	successFirst.PassiveFail()
	if snap := successFirst.Snapshot(); snap.Status != Running || snap.FailCount != 1 {
		t.Fatalf("success-then-fail: status=%v fail=%d, want Running/1", snap.Status, snap.FailCount)
	}
}

func TestNodeHealthDefaultsAndDisable(t *testing.T) {
	// 零值策略按默认处理：一次失败即下线，一次成功即恢复。
	h := NewNodeHealth("127.0.0.1:8080", HealthPolicy{}, nil)
	h.PassiveFail()
	if h.Status() != Down {
		t.Fatalf("default policy: one failure should mark Down")
	}
	h.ProbeSuccess()
	if h.Status() != Running {
		t.Fatalf("default policy: one success should restore Running")
	}

	// 健康检查关闭期间不记录事件，重新开启后从 Running 与零计数起步。
	h.SetEnabled(false)
	for i := 0; i < 5; i++ {
		h.PassiveFail()
	}
	if h.Status() != Running {
		t.Fatalf("disabled node should report Running")
	}
	h.SetEnabled(true)
	if snap := h.Snapshot(); snap.Status != Running || snap.FailCount != 0 || snap.SuccessCount != 0 {
		t.Fatalf("after re-enable: status=%v fail=%d success=%d, want Running/0/0", snap.Status, snap.FailCount, snap.SuccessCount)
	}
}

func TestNodeHealthConcurrentAccess(t *testing.T) {
	h := NewNodeHealth("127.0.0.1:8080", HealthPolicy{
		FailThreshold:    2,
		SuccessThreshold: 1,
		EjectDuration:    time.Second,
	}, nil)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				switch (i + j) % 4 {
				case 0:
					h.PassiveFail()
				case 1:
					h.Up()
				case 2:
					h.ProbeSuccess()
				default:
					_ = h.Status()
					_ = h.Snapshot()
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestAppContainerHealthDisabledIgnoresEvents(t *testing.T) {
	container := NewAppContainer()
	container.SetHealthPolicy(HealthPolicy{})
	node := container.Get("127.0.0.1", 8080)
	for i := 0; i < 5; i++ {
		node.Down()
	}
	if node.Status() != Running {
		t.Fatalf("health check disabled: status=%v, want Running", node.Status())
	}

	container.SetHealthCheck(true)
	if node.Status() != Running {
		t.Fatalf("after enabling health check: status=%v, want Running", node.Status())
	}
	node.Down()
	if node.Status() != Down {
		t.Fatalf("after enabling, one failure should mark Down")
	}
}
