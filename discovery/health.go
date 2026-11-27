package discovery

import (
	"sync"
	"time"

	"github.com/eolinker/eosc/log"
)

// Clock 返回当前时间，便于在测试中替换。
type Clock func() time.Time

// HealthPolicy 节点健康状态机策略。
//
// 所有字段的零值都按默认值处理，以兼容旧配置：
// FailThreshold=1、SuccessThreshold=1、EjectDuration=0。
type HealthPolicy struct {
	// FailThreshold 连续失败次数达到该值后摘除节点。
	FailThreshold int
	// SuccessThreshold 冷却期结束后，连续探测成功次数达到该值后恢复节点。
	SuccessThreshold int
	// EjectDuration 下线后的冷却期时长，采用 [downAt, downAt+EjectDuration) 的左闭右开区间。
	EjectDuration time.Duration
}

const (
	defaultFailThreshold    = 1
	defaultSuccessThreshold = 1
)

func normalizeHealthPolicy(p HealthPolicy) HealthPolicy {
	if p.FailThreshold <= 0 {
		p.FailThreshold = defaultFailThreshold
	}
	if p.SuccessThreshold <= 0 {
		p.SuccessThreshold = defaultSuccessThreshold
	}
	if p.EjectDuration < 0 {
		p.EjectDuration = 0
	}
	return p
}

type healthPhase uint8

const (
	healthRunning healthPhase = iota
	healthDown
	healthLeave
)

func (p healthPhase) String() string {
	switch p {
	case healthRunning:
		return "Running"
	case healthDown:
		return "Down"
	case healthLeave:
		return "Leave"
	default:
		return "Unknown"
	}
}

// HealthSnapshot 是健康状态机在某一时刻的快照，供测试和诊断使用。
type HealthSnapshot struct {
	// Status 对外可见的状态，内部阶段（冷却期、恢复中）都映射为 Down。
	Status NodeStatus
	// FailCount 当前累计的连续失败次数。
	FailCount int
	// SuccessCount 冷却期结束后累计的连续探测成功次数；冷却期内该值为 0。
	SuccessCount int
	// DownAt 进入下线状态的时刻。
	DownAt time.Time
	// EjectEnd 冷却期结束时刻，左闭右开区间的右端点。
	EjectEnd time.Time
}

// NodeHealth 是单个节点的健康状态机。
//
// 连续失败计数由主动探测失败与被动发送失败两种来源共享；连续成功计数只由
// 冷却期结束后的探测成功累积。内部阶段映射关系：
//
//	Running                      -> NodeStatus Running
//	Down（含冷却期、恢复中）       -> NodeStatus Down
//	Leave                        -> NodeStatus Leave
type NodeHealth struct {
	mu sync.Mutex

	name  string
	clock Clock

	policy  HealthPolicy
	enabled bool

	phase        healthPhase
	failCount    int
	successCount int

	downAt   time.Time
	ejectEnd time.Time
}

// NewNodeHealth 创建节点健康状态机。
// name 用于日志，通常是节点的 ip:port。clock 为 nil 时使用真实时间。
func NewNodeHealth(name string, policy HealthPolicy, clock Clock) *NodeHealth {
	if clock == nil {
		clock = time.Now
	}
	return &NodeHealth{
		name:    name,
		clock:   clock,
		policy:  normalizeHealthPolicy(policy),
		enabled: true,
		phase:   healthRunning,
	}
}

// newNodeHealth 创建节点健康状态机并指定初始开关状态。
func newNodeHealth(name string, policy HealthPolicy, clock Clock, enabled bool) *NodeHealth {
	h := NewNodeHealth(name, policy, clock)
	h.enabled = enabled
	return h
}

func (h *NodeHealth) now() time.Time {
	if h.clock == nil {
		return time.Now()
	}
	return h.clock()
}

// SetEnabled 设置健康检查开关。开关状态变化时清空计数并回到 Running（Leave 除外）。
func (h *NodeHealth) SetEnabled(enabled bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.enabled == enabled {
		return
	}
	h.enabled = enabled
	h.resetLocked()
}

// SetPolicy 更新策略。已经进入下线的节点保留其冷却期结束时刻，不做追溯调整。
func (h *NodeHealth) SetPolicy(policy HealthPolicy) {
	h.mu.Lock()
	h.policy = normalizeHealthPolicy(policy)
	h.mu.Unlock()
}

// setClock 替换时钟，仅供包内测试注入假时钟使用。
func (h *NodeHealth) setClock(clock Clock) {
	h.mu.Lock()
	if clock == nil {
		h.clock = time.Now
	} else {
		h.clock = clock
	}
	h.mu.Unlock()
}

// Reset 清空计数并回到 Running；Leave 不在健康检查参与范围内，保持原样。
func (h *NodeHealth) Reset() {
	h.mu.Lock()
	h.resetLocked()
	h.mu.Unlock()
}

func (h *NodeHealth) resetLocked() {
	if h.phase == healthLeave {
		return
	}
	h.phase = healthRunning
	h.failCount = 0
	h.successCount = 0
	h.downAt = time.Time{}
	h.ejectEnd = time.Time{}
}

// Status 返回对外可见的节点状态。健康检查关闭时一律返回 Running，
// 与旧实现中 appContainer.status 的屏蔽行为一致。
func (h *NodeHealth) Status() NodeStatus {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.statusLocked()
}

// Snapshot 返回状态机快照。
func (h *NodeHealth) Snapshot() HealthSnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	return HealthSnapshot{
		Status:       h.statusLocked(),
		FailCount:    h.failCount,
		SuccessCount: h.successCount,
		DownAt:       h.downAt,
		EjectEnd:     h.ejectEnd,
	}
}

func (h *NodeHealth) statusLocked() NodeStatus {
	if !h.enabled {
		return Running
	}
	switch h.phase {
	case healthDown:
		return Down
	case healthLeave:
		return Leave
	default:
		return Running
	}
}

// PassiveFail 记录一次被动发送失败（来自转发链路的 node.Down()）。
func (h *NodeHealth) PassiveFail() {
	h.fail("passive")
}

// ProbeFail 记录一次主动探测失败。
func (h *NodeHealth) ProbeFail() {
	h.fail("probe")
}

// Up 兼容旧的 Up 语义：视为一次成功信号（等同探测成功）。
func (h *NodeHealth) Up() {
	h.success("up")
}

// ProbeSuccess 记录一次主动探测成功。
func (h *NodeHealth) ProbeSuccess() {
	h.success("probe")
}

// Leave 将节点置为 Leave。Leave 不参与健康计数，其进入方式与原先一致。
func (h *NodeHealth) Leave() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.phase == healthLeave {
		return
	}
	from := h.phase
	h.phase = healthLeave
	h.failCount = 0
	h.successCount = 0
	h.downAt = time.Time{}
	h.ejectEnd = time.Time{}
	h.logTransitionLocked(from, healthLeave, "leave")
}

func (h *NodeHealth) fail(source string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.enabled {
		return
	}
	switch h.phase {
	case healthLeave:
		// Leave 不参与计数。
		return
	case healthRunning:
		h.failCount++
		if h.failCount >= h.policy.FailThreshold {
			from := h.phase
			now := h.now()
			h.phase = healthDown
			h.downAt = now
			h.ejectEnd = now.Add(h.policy.EjectDuration)
			h.successCount = 0
			h.logTransitionLocked(from, healthDown, source)
		}
	case healthDown:
		// 下线期间（含冷却期与恢复中）只清空已累计的成功次数，
		// 不推迟冷却期结束时刻。
		h.successCount = 0
	}
}

func (h *NodeHealth) success(source string) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if !h.enabled {
		return
	}

	now := h.now()
	switch h.phase {
	case healthLeave:
		from := h.phase
		h.phase = healthRunning
		h.failCount = 0
		h.successCount = 0
		h.downAt = time.Time{}
		h.ejectEnd = time.Time{}
		h.logTransitionLocked(from, healthRunning, source)
	case healthRunning:
		// Running 时一次成功清零失败计数。
		h.failCount = 0
		h.successCount = 0
	case healthDown:
		// [downAt, ejectEnd) 内为冷却期，探测成功既不恢复也不计数。
		if now.Before(h.ejectEnd) {
			return
		}
		h.successCount++
		if h.successCount >= h.policy.SuccessThreshold {
			from := h.phase
			h.phase = healthRunning
			h.failCount = 0
			h.successCount = 0
			h.downAt = time.Time{}
			h.ejectEnd = time.Time{}
			h.logTransitionLocked(from, healthRunning, source)
		}
	}
}

func (h *NodeHealth) logTransitionLocked(from, to healthPhase, source string) {
	eject := "-"
	if !h.ejectEnd.IsZero() {
		eject = h.ejectEnd.Format("2006-01-02 15:04:05")
	}
	log.Infof("node %s health status changed: %s -> %s, source=%s, fail=%d, success=%d, eject_end=%s",
		h.name, from, to, source, h.failCount, h.successCount, eject)
}
