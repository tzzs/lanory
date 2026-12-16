package config

import (
	"fmt"
	"strconv"
	"time"
)

// ApplySetting validates and applies one restart-time Web UI override.
// Listener, authentication, logging and demo mode stay under operator control.
func (c *Config) ApplySetting(key, value string) error {
	setBool := func(dst *bool) error {
		if value != "true" && value != "false" {
			return fmt.Errorf("%s must be true or false", key)
		}
		*dst = value == "true"
		return nil
	}
	setInt := func(dst *int, max int) error {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 || n > max {
			return fmt.Errorf("%s must be an integer from 1 to %d", key, max)
		}
		*dst = n
		return nil
	}
	setDuration := func(dst *string, min, max time.Duration) error {
		d, err := time.ParseDuration(value)
		if err != nil || d < min || d > max || d%time.Second != 0 {
			return fmt.Errorf("%s must be a whole number of seconds between %s and %s", key, min, max)
		}
		*dst = value
		return nil
	}
	switch key {
	case "discovery.enabled":
		return setBool(&c.Discovery.Enabled)
	case "discovery.interval":
		return setDuration(&c.Discovery.Interval, 5*time.Second, 24*time.Hour)
	case "discovery.auto_detect_subnets":
		return setBool(&c.Discovery.AutoDetectSubnets)
	case "discovery.rate_limit":
		return setInt(&c.Discovery.RateLimit, 65535)
	case "monitoring.enabled":
		return setBool(&c.Monitoring.Enabled)
	case "monitoring.interval":
		return setDuration(&c.Monitoring.Interval, 5*time.Second, 24*time.Hour)
	case "monitoring.timeout":
		return setDuration(&c.Monitoring.Timeout, time.Second, time.Minute)
	case "monitoring.failure_threshold":
		return setInt(&c.Monitoring.FailureThreshold, 20)
	case "monitoring.recover_confirm":
		return setInt(&c.Monitoring.RecoverConfirm, 20)
	case "topology.auto_layout":
		return setBool(&c.Topology.AutoLayout)
	case "topology.preserve_manual_layout":
		return setBool(&c.Topology.PreserveManualLayout)
	case "database.retention_days":
		return setInt(&c.Database.RetentionDays, 365)
	default:
		return fmt.Errorf("unknown or read-only setting %q", key)
	}
}
