package infraconfig

import (
	sem "GCFeed/internal/domain/semantic"
	"errors"
	"regexp"
	"slices"
	"time"
)

type SemanticConfig struct {
	Provider    string        `yaml:"provider"`
	Endpoint    string        `yaml:"endpoint"`
	Model       string        `yaml:"model"`
	Revision    string        `yaml:"revision"`
	Dimension   int           `yaml:"dimension"`
	Timeout     time.Duration `yaml:"timeout"`
	Indexing    bool          `yaml:"indexing"`
	Search      bool          `yaml:"search"`
	Capacity    int           `yaml:"capacity"`
	Concurrency int           `yaml:"concurrency"`
	Refresh     time.Duration `yaml:"refresh"`
	Lease       time.Duration `yaml:"lease"`
	MaxAttempts int           `yaml:"max_attempts"`
	MaxCalls    int64         `yaml:"max_calls"`
	MaxTokens   int64         `yaml:"max_tokens"`
	MaxMicroCNY int64         `yaml:"max_micro_cny"`
	PricePerK   int64         `yaml:"micro_cny_per_1k"`
}

func DefaultSemantic() SemanticConfig {
	return SemanticConfig{Provider: "mock", Model: "text-embedding-v4", Revision: "v1", Dimension: 512, Timeout: 5 * time.Second, Capacity: 10000, Concurrency: 2, Refresh: 15 * time.Second, Lease: 30 * time.Second, MaxAttempts: 5, MaxCalls: 32, MaxTokens: 100000, MaxMicroCNY: 50000, PricePerK: 500}
}
func (c SemanticConfig) Space() sem.Space {
	return sem.Space{Provider: c.Provider, Model: c.Model, Revision: c.Revision, Dimension: c.Dimension}
}
func (c SemanticConfig) Validate() error {
	if (c.Provider != "mock" && c.Provider != "dashscope") || c.Model != "text-embedding-v4" || !regexp.MustCompile("^[a-z0-9_-]{1,16}$").MatchString(c.Revision) ||
		!slices.Contains([]int{64, 128, 256, 512, 768, 1024, 1536, 2048}, c.Dimension) ||
		c.Concurrency < 1 || c.Concurrency > 16 || c.Capacity < 1 || c.Capacity > 100000 || c.Capacity*c.Dimension > 32000000 ||
		c.Refresh < time.Second || c.Timeout <= 0 || c.Timeout > 30*time.Second || c.Lease < c.Timeout+time.Second || c.Lease > time.Hour || c.MaxAttempts < 1 || c.MaxAttempts > 20 ||
		c.MaxCalls < 1 || c.MaxTokens < 1 || c.MaxMicroCNY < 1 || c.PricePerK < 500 || c.PricePerK > 1000000 {
		return errors.New("invalid semantic provider, space, limits or budget")
	}
	return nil
}
