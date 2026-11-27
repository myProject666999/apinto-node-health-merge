package static

import (
	"testing"

	"github.com/eolinker/apinto/discovery"
)

func discoveryContainer() discovery.IAppContainer {
	return discovery.NewAppContainer()
}

func saneConfig() *Config {
	return &Config{
		HealthOn: true,
		Health: &HealthConfig{
			Scheme:           "HTTP",
			Method:           "GET",
			URL:              "/health",
			SuccessCode:      200,
			Period:           1,
			Timeout:          1000,
			FailThreshold:    3,
			SuccessThreshold: 2,
			EjectDuration:    30,
		},
	}
}

func TestConfigValidate(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		wantErr bool
	}{
		{"valid", func(c *Config) {}, false},
		{"zero values use defaults", func(c *Config) {
			c.Health.FailThreshold = 0
			c.Health.SuccessThreshold = 0
			c.Health.EjectDuration = 0
		}, false},
		{"negative fail threshold", func(c *Config) { c.Health.FailThreshold = -1 }, true},
		{"negative success threshold", func(c *Config) { c.Health.SuccessThreshold = -1 }, true},
		{"negative eject duration", func(c *Config) { c.Health.EjectDuration = -1 }, true},
		{"health on without health block", func(c *Config) { c.Health = nil }, true},
		{"health off without health block", func(c *Config) {
			c.HealthOn = false
			c.Health = nil
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := saneConfig()
			tc.mutate(cfg)
			err := cfg.Validate()
			if tc.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// TestCreateAndResetAgreeOnInvalidConfig 创建路径与 Reset 更新路径对非法值
// 给出同样的错误。
func TestCreateAndResetAgreeOnInvalidConfig(t *testing.T) {
	bad := saneConfig()
	bad.Health.EjectDuration = -1

	_, createErr := Create("id", "name", bad, nil)
	if createErr == nil {
		t.Fatal("Create accepted a negative eject_duration")
	}
	if checkErr := CheckConfig(bad, nil); checkErr == nil || checkErr.Error() != createErr.Error() {
		t.Fatalf("factory check error %v differs from create error %v", checkErr, createErr)
	}

	s := &static{services: discoveryContainer(), cfg: saneConfig()}
	if err := s.Reset(bad, nil); err == nil {
		t.Fatal("Reset accepted a negative eject_duration")
	} else if err.Error() != createErr.Error() {
		t.Fatalf("Reset error %q differs from Create error %q", err.Error(), createErr.Error())
	}
	// 失败后原配置保持不变。
	if s.cfg != saneConfig() && s.cfg.Health.EjectDuration != 30 {
		t.Fatalf("Reset mutated cfg after failure: %+v", s.cfg)
	}
}

// TestResetFailureKeepsCfgAndCanRetry 校验失败时不提交 s.cfg，
// 因此同一份配置重试不会被 reflect.DeepEqual 当成无变化。
func TestResetFailureKeepsCfgAndCanRetry(t *testing.T) {
	initial := saneConfig()
	s := &static{services: discoveryContainer(), cfg: initial}

	bad := saneConfig()
	bad.Health.SuccessThreshold = -1
	if err := s.Reset(bad, nil); err == nil {
		t.Fatal("expected validation error")
	}
	if s.cfg != initial {
		t.Fatal("Reset committed cfg despite failure")
	}

	// 再次提交同一份非法配置仍会报错，而不是被当成无变化。
	if err := s.Reset(bad, nil); err == nil {
		t.Fatal("second submit of invalid config should still fail")
	}
}
