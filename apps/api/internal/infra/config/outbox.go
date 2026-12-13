package infraconfig

import (
	"errors"
	"time"
)

type OutboxConfig struct {
	Batch          int           `yaml:"batch"`
	Concurrency    int           `yaml:"concurrency"`
	Poll           time.Duration `yaml:"poll"`
	Lease          time.Duration `yaml:"lease"`
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	WriteTimeout   time.Duration `yaml:"write_timeout"`
	ConfirmTimeout time.Duration `yaml:"confirm_timeout"`
	RetryBase      time.Duration `yaml:"retry_base"`
	RetryMax       time.Duration `yaml:"retry_max"`
	MaxAttempts    int           `yaml:"max_attempts"`
	Retention      time.Duration `yaml:"retention"`
	Maintenance    time.Duration `yaml:"maintenance"`
}

func DefaultOutbox() OutboxConfig {
	return OutboxConfig{
		Batch: 16, Concurrency: 4, Poll: 500 * time.Millisecond, Lease: 30 * time.Second,
		ConnectTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, ConfirmTimeout: 3 * time.Second,
		RetryBase: time.Second, RetryMax: 5 * time.Minute, MaxAttempts: 20,
		Retention: 7 * 24 * time.Hour, Maintenance: 5 * time.Second,
	}
}

func (c OutboxConfig) Validate() error {
	if c.Batch < 1 || c.Concurrency < 1 || c.MaxAttempts < 1 || c.Poll <= 0 || c.ConnectTimeout <= 0 || c.WriteTimeout <= 0 || c.ConfirmTimeout <= 0 ||
		c.Lease <= c.WriteTimeout+c.ConfirmTimeout || c.RetryBase < time.Millisecond || c.RetryMax < c.RetryBase || c.Retention <= 0 || c.Maintenance <= 0 {
		return errors.New("invalid outbox settings: positive budgets and lease > write_timeout + confirm_timeout required")
	}
	return nil
}
