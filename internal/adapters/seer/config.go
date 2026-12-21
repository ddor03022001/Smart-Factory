package seer

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// EnvConfig aggregates all SEER-specific settings loaded from environment variables.
// No robot IP, port, or deviceId is hard-coded inside the driver.
type EnvConfig struct {
	Client           ClientConfig
	PollInterval     time.Duration
	StaleAfter       time.Duration
	BindingsFile     string
	BindingsCache    string
	BindingsJSON     string
	LayerID          string
	MapVersion       int
	StateFile        string
	MaxSeenCommands  int
	SeenCommandTTL   time.Duration
}

// LoadEnvConfig reads SEER adapter environment variables and validates them.
func LoadEnvConfig() (EnvConfig, error) {
	statusPort, err := envInt("SEER_STATUS_PORT", 19204, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	controlPort, err := envInt("SEER_CONTROL_PORT", 19205, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	navPort, err := envInt("SEER_NAV_PORT", 19206, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	cfgPort, err := envInt("SEER_CONFIG_PORT", 19207, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	otherPort, err := envInt("SEER_OTHER_PORT", 19210, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	dialTimeout, err := envDurationMS("SEER_DIAL_TIMEOUT_MS", 2000)
	if err != nil {
		return EnvConfig{}, err
	}
	readTimeout, err := envDurationMS("SEER_READ_TIMEOUT_MS", 2000)
	if err != nil {
		return EnvConfig{}, err
	}
	writeTimeout, err := envDurationMS("SEER_WRITE_TIMEOUT_MS", 2000)
	if err != nil {
		return EnvConfig{}, err
	}
	backoffMin, err := envDurationMS("SEER_BACKOFF_MIN_MS", 200)
	if err != nil {
		return EnvConfig{}, err
	}
	backoffMax, err := envDurationMS("SEER_BACKOFF_MAX_MS", 5000)
	if err != nil {
		return EnvConfig{}, err
	}
	maxBody, err := envInt("SEER_MAX_BODY_BYTES", int(DefaultMaxBodyBytes), 1024)
	if err != nil {
		return EnvConfig{}, err
	}
	preempt, err := envBool("SEER_PREEMPT_CONTROL", false)
	if err != nil {
		return EnvConfig{}, err
	}
	priorityConn, err := envBool("SEER_PRIORITY_CONN", true)
	if err != nil {
		return EnvConfig{}, err
	}
	pollInterval, err := envDurationMS("SEER_POLL_INTERVAL_MS", int(DefaultPollInterval/time.Millisecond))
	if err != nil {
		return EnvConfig{}, err
	}
	staleAfter, err := envDurationMS("SEER_STALE_AFTER_MS", int(DefaultStaleAfter/time.Millisecond))
	if err != nil {
		return EnvConfig{}, err
	}
	mapVersion, err := envInt("SEER_MAP_VERSION", 0, 0)
	if err != nil {
		return EnvConfig{}, err
	}
	maxSeen, err := envInt("SEER_MAX_SEEN_COMMANDS", DefaultMaxSeenCommands, 1)
	if err != nil {
		return EnvConfig{}, err
	}
	seenTTLHours, err := envInt("SEER_SEEN_CMD_TTL_HOURS", int(DefaultSeenCommandTTL/time.Hour), 1)
	if err != nil {
		return EnvConfig{}, err
	}

	out := EnvConfig{
		Client: ClientConfig{
			Host:            envStr("SEER_HOST", "127.0.0.1"),
			StatusPort:      statusPort,
			ControlPort:     controlPort,
			NavigationPort:  navPort,
			ConfigPort:      cfgPort,
			OtherPort:       otherPort,
			DialTimeout:     dialTimeout,
			ReadTimeout:     readTimeout,
			WriteTimeout:    writeTimeout,
			BackoffMin:      backoffMin,
			BackoffMax:      backoffMax,
			MaxBodyBytes:        uint32(maxBody),
			DisablePriorityConn: !priorityConn,
			PreemptControl:      preempt,
			PreemptNickName:     envStr("SEER_PREEMPT_NICKNAME", "smartfactory-adapter-seer"),
		},
		PollInterval:    pollInterval,
		StaleAfter:      staleAfter,
		BindingsFile:    strings.TrimSpace(os.Getenv("SEER_BINDINGS_FILE")),
		BindingsCache:   envStr("SEER_BINDINGS_CACHE_FILE", "./data/seer-bindings.cache.json"),
		BindingsJSON:    strings.TrimSpace(os.Getenv("SEER_BINDINGS_JSON")),
		LayerID:         strings.TrimSpace(os.Getenv("SEER_LAYER_ID")),
		MapVersion:      mapVersion,
		StateFile:       envStr("SEER_STATE_FILE", "./data/seer-state.json"),
		MaxSeenCommands: maxSeen,
		SeenCommandTTL:  time.Duration(seenTTLHours) * time.Hour,
	}
	if err := out.Client.Validate(); err != nil {
		return EnvConfig{}, err
	}
	return out, nil
}

func envStr(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envInt(key string, def, minVal int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < minVal {
		return 0, fmt.Errorf("seer config: %s must be an integer >= %d, got %q", key, minVal, raw)
	}
	return n, nil
}

func envDurationMS(key string, defMS int) (time.Duration, error) {
	n, err := envInt(key, defMS, 1)
	if err != nil {
		return 0, err
	}
	return time.Duration(n) * time.Millisecond, nil
}

func envBool(key string, def bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("seer config: %s must be boolean, got %q", key, raw)
	}
	return b, nil
}
