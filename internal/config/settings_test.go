package config

import "testing"

func TestApplySetting(t *testing.T) {
	cfg := Default()
	for key, value := range map[string]string{
		"discovery.interval": "1ns", "monitoring.interval": "4s", "monitoring.timeout": "500ms",
		"auth.allow_lan": "true", "demo.enabled": "true", "monitoring.failure_threshold": "0",
		"database.retention_days": "-1", "discovery.enabled": "not a boolean",
	} {
		if err := cfg.ApplySetting(key, value); err == nil {
			t.Errorf("accepted %s=%s", key, value)
		}
	}
	if cfg.Monitoring.Timeout != Default().Monitoring.Timeout || cfg.Auth.AllowLAN || cfg.Demo.Enabled {
		t.Fatal("rejected settings changed the config")
	}
	for key, value := range map[string]string{
		"monitoring.enabled": "false", "monitoring.timeout": "4s", "discovery.interval": "2m",
		"monitoring.failure_threshold": "4", "database.retention_days": "14",
	} {
		if err := cfg.ApplySetting(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.Monitoring.Enabled || cfg.Monitoring.Timeout != "4s" || cfg.Discovery.Interval != "2m" ||
		cfg.Monitoring.FailureThreshold != 4 || cfg.Database.RetentionDays != 14 {
		t.Fatal("valid changes did not reach engine configuration")
	}
}
