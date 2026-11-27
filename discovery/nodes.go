package discovery

import (
	"fmt"
)

var (
	_ INodes = (*appContainer)(nil)
)

type INodes interface {
	Get(ip string, port int) INode
	All() []INode
	SetHealthCheck(isHealthCheck bool)
	// SetHealthPolicy 设置节点健康状态机策略。
	SetHealthPolicy(policy HealthPolicy)
}

func (ac *appContainer) Get(ip string, port int) INode {
	id := fmt.Sprintf("%s:%d", ip, port)

	node, has := ac.nodes.Get(id)

	if has {
		return node
	}
	ac.lock.Lock()
	defer ac.lock.Unlock()
	node, has = ac.nodes.Get(id)
	if has {
		return node
	}

	policy := ac.healthPolicy
	ac.nodes.Set(id, newBaseNode(id, ip, port, policy, ac.nodeHealthEnabled(), ac.clock))
	node, _ = ac.nodes.Get(id)
	return node
}

func (ac *appContainer) All() []INode {

	return ac.nodes.List()
}
