package infraconfig

import "time"

type AssistantConfig struct {
	Model       string        `yaml:"model"`
	Timeout     time.Duration `yaml:"timeout"`
	Concurrency int           `yaml:"concurrency"`
	PerMinute   int           `yaml:"per_minute"`
	DailyCalls  int           `yaml:"daily_calls"`
	DailyTokens int           `yaml:"daily_tokens"`
}

func DefaultAssistant() AssistantConfig {
	return AssistantConfig{Model: "deepseek-flash", Timeout: 55 * time.Second, Concurrency: 4, PerMinute: 8, DailyCalls: 100, DailyTokens: 200000}
}
