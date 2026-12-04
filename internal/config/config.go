// Package config loads and validates the JSON configuration file.
package config

import (
	"encoding/json"
	"fmt"
	"os"

	"relayguard/internal/cost"
)

type Provider struct {
	Name        string     `json:"name"`
	Type        string     `json:"type"` // mock | openai | anthropic
	BaseURL     string     `json:"base_url"`
	APIKeyEnv   string     `json:"api_key_env"` // name of the env var holding the key (never put keys in the file)
	Model       string     `json:"model"`
	BaseDelayMs int        `json:"base_delay_ms"` // mock only
	Price       cost.Price `json:"price"`
}

type Route struct {
	Strategy         string   `json:"strategy"`          // priority | cheapest | lowest_p95
	Providers        []string `json:"providers"`         // candidates, primary first
	AllowedProviders []string `json:"allowed_providers"` // privacy allowlist; empty = no restriction
	MaxCostUSD       float64  `json:"max_cost_usd"`      // worst-case cost cap per request; 0 = no cap
	TimeoutMs        int      `json:"timeout_ms"`        // overall request deadline
	AttemptTimeoutMs int      `json:"attempt_timeout_ms"`
	LogContent       bool     `json:"log_content"` // store a redacted prompt preview in the ledger
}

type Tenant struct {
	Name      string  `json:"name"`
	APIKeyEnv string  `json:"api_key_env"`
	APIKey    string  `json:"api_key"` // dev convenience only; prefer api_key_env
	RPS       float64 `json:"rps"`
	Burst     int     `json:"burst"`
}

type Retry struct {
	MaxAttemptsPerProvider int `json:"max_attempts_per_provider"`
	Budget                 int `json:"budget"` // total retries allowed across one request
	BaseMs                 int `json:"base_ms"`
	MaxMs                  int `json:"max_ms"`
}

type Breaker struct {
	FailureThreshold int `json:"failure_threshold"`
	CooldownMs       int `json:"cooldown_ms"`
}

type Config struct {
	Listen     string           `json:"listen"`
	AdminKey   string           `json:"admin_key"`
	LedgerPath string           `json:"ledger_path"` // optional JSONL file
	Providers  []Provider       `json:"providers"`
	Routes     map[string]Route `json:"routes"`
	Tenants    []Tenant         `json:"tenants"`
	Retry      Retry            `json:"retry"`
	Breaker    Breaker          `json:"breaker"`
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) applyDefaults() {
	if c.Listen == "" {
		c.Listen = ":8080"
	}
	if c.Retry.MaxAttemptsPerProvider < 1 {
		c.Retry.MaxAttemptsPerProvider = 1
	}
	if c.Retry.BaseMs <= 0 {
		c.Retry.BaseMs = 50
	}
	if c.Retry.MaxMs <= 0 {
		c.Retry.MaxMs = 500
	}
	if c.Breaker.FailureThreshold < 1 {
		c.Breaker.FailureThreshold = 3
	}
	if c.Breaker.CooldownMs <= 0 {
		c.Breaker.CooldownMs = 10000
	}
	for i := range c.Tenants {
		if c.Tenants[i].APIKey == "" && c.Tenants[i].APIKeyEnv != "" {
			c.Tenants[i].APIKey = os.Getenv(c.Tenants[i].APIKeyEnv)
		}
	}
	if v := os.Getenv("RELAYGUARD_ADMIN_KEY"); v != "" {
		c.AdminKey = v
	}
}

func (c *Config) Validate() error {
	known := map[string]bool{}
	for _, p := range c.Providers {
		if p.Name == "" {
			return fmt.Errorf("provider with empty name")
		}
		if known[p.Name] {
			return fmt.Errorf("duplicate provider %q", p.Name)
		}
		switch p.Type {
		case "mock", "openai", "anthropic":
		default:
			return fmt.Errorf("provider %q: unknown type %q", p.Name, p.Type)
		}
		known[p.Name] = true
	}
	if _, ok := c.Routes["default"]; !ok {
		return fmt.Errorf(`config needs a "default" route`)
	}
	for name, r := range c.Routes {
		if len(r.Providers) == 0 {
			return fmt.Errorf("route %q has no providers", name)
		}
		for _, p := range append(append([]string{}, r.Providers...), r.AllowedProviders...) {
			if !known[p] {
				return fmt.Errorf("route %q references unknown provider %q", name, p)
			}
		}
		switch r.Strategy {
		case "", "priority", "cheapest", "lowest_p95":
		default:
			return fmt.Errorf("route %q: unknown strategy %q", name, r.Strategy)
		}
		if r.TimeoutMs <= 0 {
			return fmt.Errorf("route %q: timeout_ms is required", name)
		}
	}
	return nil
}
