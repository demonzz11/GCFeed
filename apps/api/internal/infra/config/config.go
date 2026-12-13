package infraconfig

import (
	domainsearch "GCFeed/internal/domain/search"
	"errors"
	"os"
	"strings"

	"github.com/goccy/go-yaml"
)

var ErrEmptyConfigPath = errors.New("config file path is empty")
var ErrReadConfigFailed = errors.New("read config file failed")
var ErrUnmarshalConfigFailed = errors.New("unmarshal config failed")

// LoadConfig 读取 YAML 配置文件，并反序列化为应用启动配置。
func LoadConfig(path string) (*Config, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, ErrEmptyConfigPath
	}

	content, err := os.ReadFile(path)
	if err != nil {
		return nil, ErrReadConfigFailed
	}
	cfg := &Config{Assistant: DefaultAssistant(), Hybrid: domainsearch.DefaultHybrid(), Outbox: DefaultOutbox(), Semantic: DefaultSemantic()}
	if err := yaml.Unmarshal(content, cfg); err != nil {
		return nil, ErrUnmarshalConfigFailed
	}

	// 这里不做复杂默认值填充，让配置问题尽早在启动阶段暴露。
	if err := cfg.Semantic.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.Hybrid.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}
