package config

import "testing"

func TestShippedConfigsLoad(t *testing.T) {
	for _, f := range []string{"../../config/relayguard.json", "../../config/relayguard.real.example.json"} {
		if _, err := Load(f); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
}

func TestValidateRejectsBadRoute(t *testing.T) {
	c := &Config{Providers: []Provider{{Name: "a", Type: "mock"}},
		Routes: map[string]Route{"default": {Providers: []string{"ghost"}, TimeoutMs: 100}}}
	if err := c.Validate(); err == nil {
		t.Fatal("unknown provider reference must be rejected")
	}
}
