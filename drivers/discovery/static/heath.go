package static

import (
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/eolinker/apinto/discovery"
	health_check_http "github.com/eolinker/apinto/health-check-http"
)

// HealthPolicy 由健康检查配置换算得到的状态机策略。
func (c *Config) HealthPolicy() discovery.HealthPolicy {
	if c == nil || c.Health == nil {
		return discovery.HealthPolicy{}
	}
	return discovery.HealthPolicy{
		FailThreshold:    c.Health.FailThreshold,
		SuccessThreshold: c.Health.SuccessThreshold,
		EjectDuration:    time.Duration(c.Health.EjectDuration) * time.Second,
	}
}

type HeathCheckHandler struct {
	healthOn bool
	checker  *health_check_http.HTTPCheck
	nodes    discovery.INodes
}

func NewHeathCheckHandler(nodes discovery.INodes, cfg *Config) *HeathCheckHandler {
	h := &HeathCheckHandler{
		nodes: nodes,
	}
	_ = h.reset(cfg)
	return h
}

// reset 应用新配置。
//
// 校验在最前面完成，失败时 s.healthOn、探测器与节点状态都保持原样。
// 关闭健康检查时不记录任何健康事件，并清空已有计数；重新开启时所有节点
// 从 Running 与零计数起步，避免陈旧的 Down 在重启后立刻显现。
func (s *HeathCheckHandler) reset(cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	policy := cfg.HealthPolicy()

	if !cfg.HealthOn {
		s.healthOn = false
		s.nodes.SetHealthCheck(false)
		s.nodes.SetHealthPolicy(policy)
		if s.checker != nil {
			s.checker.Stop()
			s.checker = nil
		}
		return nil
	}

	checker := health_check_http.NewHTTPCheck(
		health_check_http.Config{
			Protocol:    cfg.Health.Scheme,
			Method:      cfg.Health.Method,
			URL:         cfg.Health.URL,
			SuccessCode: cfg.Health.SuccessCode,
			Period:      time.Duration(cfg.Health.Period) * time.Second,
			Timeout:     time.Duration(cfg.Health.Timeout) * time.Millisecond,
		})
	checker.Check(s.nodes)
	if s.checker != nil {
		s.checker.Stop()
	}

	s.healthOn = true
	s.nodes.SetHealthCheck(true)
	s.nodes.SetHealthPolicy(policy)
	s.checker = checker

	return nil
}

func (s *HeathCheckHandler) stop() {

	checker := s.checker
	if checker != nil {
		s.checker = nil
		checker.Stop()
	}
}

func fields(str string) []string {
	words := strings.FieldsFunc(strings.Join(strings.Split(str, ";"), " ; "), func(r rune) bool {
		return unicode.IsSpace(r)
	})
	return words
}

// validIP 判断ip是否合法
func validIP(ip string) bool {
	match, err := regexp.MatchString(`^(?:(?:1[0-9][0-9]\.)|(?:2[0-4][0-9]\.)|(?:25[0-5]\.)|(?:[1-9][0-9]\.)|(?:[0-9]\.)){3}(?:(?:1[0-9][0-9])|(?:2[0-4][0-9])|(?:25[0-5])|(?:[1-9][0-9])|(?:[0-9]))$`, ip)
	if err != nil {
		return false
	}
	return match
}
