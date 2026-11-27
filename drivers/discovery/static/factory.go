package static

import (
	"github.com/eolinker/apinto/drivers"
	"github.com/eolinker/eosc"
)

var name = "discovery_static"

// Register 注册静态服务发现的驱动工厂
func Register(register eosc.IExtenderDriverRegister) {
	_ = register.RegisterExtenderDriver(name, NewFactory())
}
func NewFactory() eosc.IExtenderDriverFactory {
	return drivers.NewFactory[Config](Create, CheckConfig)
}

// CheckConfig 与创建路径共用同一套校验，保证驱动创建与 Reset 更新
// 对非法值给出同样的错误。
func CheckConfig(cfg *Config, workers map[eosc.RequireId]eosc.IWorker) error {
	return cfg.Validate()
}
