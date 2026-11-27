package discovery

import (
	"fmt"

	"github.com/eolinker/eosc/eocontext"
)

// NodeStatus 节点状态类型
type NodeStatus = eocontext.NodeStatus

const (
	//Running 节点运行中状态
	Running = eocontext.Running
	//Down 节点不可用状态
	Down = eocontext.Down
	//Leave 节点离开状态
	Leave = eocontext.Leave
)

// INode 服务发现节点。
//
// Down 表示被动发送失败，ProbeFail/ProbeSuccess 表示主动健康探测结果，
// 两种信号在节点持有的健康状态机内合并计数。
type INode interface {
	IP() string
	ID() string
	Addr() string
	Port() int
	Status() NodeStatus
	// Up 兼容旧接口，等价于一次探测成功。
	Up()
	// Down 记录一次被动发送失败。
	Down()
	Leave()
	// ProbeSuccess 记录一次主动探测成功。
	ProbeSuccess()
	// ProbeFail 记录一次主动探测失败。
	ProbeFail()
	// Snapshot 返回健康状态机快照，供诊断与测试使用。
	Snapshot() HealthSnapshot
}

type _BaseNode struct {
	id   string
	ip   string
	port int

	health *NodeHealth
}

func newBaseNode(id string, ip string, port int, policy HealthPolicy, enabled bool, clock Clock) *_BaseNode {
	health := newNodeHealth(id, policy, clock, enabled)
	return &_BaseNode{id: id, ip: ip, port: port, health: health}
}

func (n *_BaseNode) ID() string {
	return n.id
}

func (n *_BaseNode) IP() string {
	return n.ip
}

func (n *_BaseNode) Port() int {
	return n.port
}

func (n *_BaseNode) Status() eocontext.NodeStatus {
	return n.health.Status()
}

// Addr 返回节点地址
func (n *_BaseNode) Addr() string {
	if n.port == 0 {
		return n.ip
	}
	return fmt.Sprintf("%s:%d", n.ip, n.port)
}

// Up 将节点状态置为运行中（兼容旧接口，等价于一次探测成功）。
func (n *_BaseNode) Up() {
	n.health.Up()
}

// Down 记录一次被动发送失败。
func (n *_BaseNode) Down() {
	n.health.PassiveFail()
}

// Leave 将节点状态置为离开，不参与健康计数。
func (n *_BaseNode) Leave() {
	n.health.Leave()
}

func (n *_BaseNode) ProbeSuccess() {
	n.health.ProbeSuccess()
}

func (n *_BaseNode) ProbeFail() {
	n.health.ProbeFail()
}

func (n *_BaseNode) Snapshot() HealthSnapshot {
	return n.health.Snapshot()
}

// Attrs 属性集合
type Attrs = eocontext.Attrs
type Node struct {
	INode
	label Attrs
}

func NewNode(INode INode, label Attrs) eocontext.INode {
	return &Node{INode: INode, label: label}
}

func (n *Node) GetAttrs() eocontext.Attrs {
	return n.label
}

func (n *Node) GetAttrByName(name string) (string, bool) {
	v, h := n.label[name]
	return v, h
}
