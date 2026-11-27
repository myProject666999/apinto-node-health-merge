package health_check_http

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/eolinker/eosc/log"

	"github.com/eolinker/apinto/discovery"
)

var (
	_ discovery.IHealthChecker = (*HTTPCheck)(nil)
)

// NewHTTPCheck 创建HTTPCheck
func NewHTTPCheck(config Config) *HTTPCheck {
	ctx, cancel := context.WithCancel(context.Background())

	checker := &HTTPCheck{
		config: &config,
		ctx:    ctx,
		cancel: cancel,

		client: &http.Client{},
		locker: sync.RWMutex{},
	}

	return checker
}

// HTTPCheck HTTP健康检查结构,实现了IHealthChecker接口
type HTTPCheck struct {
	config *Config
	nodes  discovery.INodes
	ctx    context.Context
	cancel context.CancelFunc
	client *http.Client
	locker sync.RWMutex
}

func (h *HTTPCheck) Check(nodes discovery.INodes) {
	go h.doCheckLoop(nodes)
}

// doCheckLoop 定时检查，维护了一个待检测节点集合
func (h *HTTPCheck) doCheckLoop(nodes discovery.INodes) {
	if h.config.Period < 1 {
		return
	}
	ticker := time.NewTicker(h.config.Period)

	defer ticker.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-ticker.C:
			{
				h.check(nodes)
			}
		}
	}
}

// Stop 停止HTTPCheck，中止定时检查
func (h *HTTPCheck) Stop() {
	h.cancel()

}

// check 对待检查的节点集合进行检测。
//
// 探测结果只有在探测器仍然存活时才计入节点：Stop 之后返回的旧结果，
// 无论成功还是因取消而失败，都不会写入任何节点。
func (h *HTTPCheck) check(nodes discovery.INodes) {
	if h.ctx.Err() != nil {
		return
	}
	client := &http.Client{Timeout: h.config.Timeout}
	for _, ns := range nodes.All() {
		if h.ctx.Err() != nil {
			return
		}
		uri := fmt.Sprintf("%s://%s/%s", h.config.Protocol, strings.TrimSuffix(ns.Addr(), "/"), strings.TrimPrefix(h.config.URL, "/"))
		request, err := http.NewRequestWithContext(h.ctx, h.config.Method, uri, nil)
		if err != nil {
			log.Error(sanitizeProbeError(err, h.config.Protocol, ns.Addr(), h.config.URL))
			h.probeFailed(ns)
			continue
		}
		resp, err := client.Do(request)
		if err != nil {
			// 探测器被停止导致的取消错误不计入节点。
			if h.ctx.Err() != nil {
				continue
			}
			log.Error(sanitizeProbeError(err, h.config.Protocol, ns.Addr(), h.config.URL))
			h.probeFailed(ns)
			continue
		}
		resp.Body.Close()
		// 旧探测器在 Stop 之后返回的结果不计入任何节点。
		if h.ctx.Err() != nil {
			continue
		}
		if h.config.SuccessCode != resp.StatusCode {
			log.Errorf("node %s health check unexpected status code: got %d, want %d", ns.Addr(), resp.StatusCode, h.config.SuccessCode)
			h.probeFailed(ns)
			continue
		}
		h.probeSuccess(ns)
	}
}

func (h *HTTPCheck) probeFailed(node discovery.INode) {
	node.ProbeFail()
}

func (h *HTTPCheck) probeSuccess(node discovery.INode) {
	node.ProbeSuccess()
}

// sanitizeProbeError 只保留 scheme、节点地址与路径，丢弃可能带令牌的 query。
func sanitizeProbeError(err error, scheme, addr, rawPath string) string {
	reason := err.Error()
	if urlErr, ok := err.(*url.Error); ok {
		if urlErr.Err != nil {
			reason = urlErr.Err.Error()
		} else {
			reason = urlErr.Error()
		}
	}
	path := rawPath
	if u, parseErr := url.Parse(rawPath); parseErr == nil {
		path = u.Path
	}
	return fmt.Sprintf("health check %s://%s/%s failed: %s", scheme, addr, strings.TrimPrefix(path, "/"), reason)
}
