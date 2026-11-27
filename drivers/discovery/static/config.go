package static

import (
	"fmt"
)

// Config 静态服务发现配置
type Config struct {
	HealthOn bool          `json:"health_on" label:"是否开启健康检查"`
	Health   *HealthConfig `json:"health" label:"健康检查配置" switch:"health_on===true"`
}

// HealthConfig 健康检查配置
type HealthConfig struct {
	Scheme      string `json:"scheme" enum:"HTTP,HTTPS" label:"请求协议"`
	Method      string `json:"method" enum:"GET,POST,PUT" label:"请求方式"`
	URL         string `json:"url" label:"请求URL"`
	SuccessCode int    `json:"success_code" label:"成功状态码" minimum:"100" description:"最小值：100"`
	Period      int    `json:"period" label:"检查频率" minimum:"1" default:"30" description:"单位：s，最小值：1"`
	Timeout     int    `json:"timeout" label:"超时时间" description:"单位：ms"`
	// FailThreshold 连续失败次数达到该值后下线，零值按 1 处理。
	FailThreshold int `json:"fail_threshold" label:"失败阈值" minimum:"1" default:"1" description:"连续失败次数，零值按 1 处理"`
	// SuccessThreshold 冷却期结束后连续探测成功次数达到该值后恢复，零值按 1 处理。
	SuccessThreshold int `json:"success_threshold" label:"成功阈值" minimum:"1" default:"1" description:"连续成功次数，零值按 1 处理"`
	// EjectDuration 下线后的冷却期，单位：s，零值表示不冷却。
	EjectDuration int `json:"eject_duration" label:"冷却期" minimum:"0" default:"0" description:"单位：s，最小值：0"`
}

// Validate 校验配置。创建路径与 Reset 更新路径都调用它，保证两者给出同样的错误。
func (c *Config) Validate() error {
	if c == nil {
		return fmt.Errorf("static discovery config is nil")
	}
	if c.HealthOn && c.Health == nil {
		return fmt.Errorf("health config is required when health_on is true")
	}
	if c.Health == nil {
		return nil
	}
	if c.Health.FailThreshold < 0 {
		return fmt.Errorf("health fail_threshold must not be negative: %d", c.Health.FailThreshold)
	}
	if c.Health.SuccessThreshold < 0 {
		return fmt.Errorf("health success_threshold must not be negative: %d", c.Health.SuccessThreshold)
	}
	if c.Health.EjectDuration < 0 {
		return fmt.Errorf("health eject_duration must not be negative: %d", c.Health.EjectDuration)
	}
	return nil
}
