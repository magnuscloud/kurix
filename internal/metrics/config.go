package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Config remembers, per cluster context, the Prometheus service the person
// chose, in a small file next to Kurix's other local settings.
type Config struct {
	Path string
	mu   sync.Mutex
}

// DefaultConfig is $KURIX_HOME/prometheus.json (default ~/.kurix).
func DefaultConfig() *Config {
	home := os.Getenv("KURIX_HOME")
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return &Config{}
		}
		home = filepath.Join(h, ".kurix")
	}
	return &Config{Path: filepath.Join(home, "prometheus.json")}
}

func (c *Config) load() map[string]string {
	m := map[string]string{}
	if c == nil || c.Path == "" {
		return m
	}
	if b, err := os.ReadFile(c.Path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// Get returns the chosen service for a context, or "".
func (c *Config) Get(context string) string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.load()[context]
}

// Set stores (or, with "", clears) the choice for a context.
func (c *Config) Set(context, target string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.load()
	if target == "" {
		delete(m, context)
	} else {
		m[context] = target
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(c.Path, append(b, '\n'), 0o600)
}
