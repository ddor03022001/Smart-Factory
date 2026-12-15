// Package config loads service settings from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"
)

// Config is the union of settings used by the three services.
type Config struct {
	Site        string
	Zone        string
	DeviceID    string
	DeviceClass string
	MQTTURL     string
	MQTTUser    string
	MQTTPass    string
	DatabaseURL string
	HTTPAddr    string
	LogLevel    string

	TelemetryInterval time.Duration
	SafetyTimeout     time.Duration
	StaleAfter        time.Duration

	// PLC settings (used by PLC adapters such as adapter-asrs-gantry).
	PLCHost           string
	PLCPort           int
	PLCRack           int
	PLCSlot           int
	PLCDBNumber       int
	PLCPollInterval   time.Duration
	PLCTimeout        time.Duration
	PLCReconnectDelay time.Duration
	PLCClockTimeout   time.Duration
}

// Load reads the environment, applying dev defaults, and validates it.
func Load() (Config, error) {
	c := Config{
		Site:        get("SITE_ID", "SITE01"),
		Zone:        get("ZONE_ID", "ZONE_A"),
		DeviceID:    get("DEVICE_ID", "SHUTTLE_001"),
		DeviceClass: get("DEVICE_CLASS", "shuttle"),
		MQTTURL:     get("MQTT_URL", "tcp://localhost:1883"),
		MQTTUser:    os.Getenv("MQTT_USERNAME"),
		MQTTPass:    os.Getenv("MQTT_PASSWORD"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		HTTPAddr:    get("HTTP_ADDR", ":8080"),
		LogLevel:    get("LOG_LEVEL", "info"),
		PLCHost:     get("PLC_HOST", "127.0.0.1"),
	}
	var err error
	if c.TelemetryInterval, err = duration("TELEMETRY_INTERVAL_MS", 200); err != nil {
		return c, err
	}
	if c.SafetyTimeout, err = duration("SAFETY_TIMEOUT_MS", 1000); err != nil {
		return c, err
	}
	if c.StaleAfter, err = duration("STALE_AFTER_MS", 5000); err != nil {
		return c, err
	}
	if c.PLCPort, err = intVal("PLC_PORT", 1102, 1); err != nil {
		return c, err
	}
	if c.PLCRack, err = intVal("PLC_RACK", 0, 0); err != nil {
		return c, err
	}
	if c.PLCSlot, err = intVal("PLC_SLOT", 1, 0); err != nil {
		return c, err
	}
	if c.PLCDBNumber, err = intVal("PLC_DB_NUMBER", 999, 1); err != nil {
		return c, err
	}
	if c.PLCPollInterval, err = duration("PLC_POLL_INTERVAL_MS", 200); err != nil {
		return c, err
	}
	if c.PLCTimeout, err = duration("PLC_TIMEOUT_MS", 3000); err != nil {
		return c, err
	}
	if c.PLCReconnectDelay, err = duration("PLC_RECONNECT_INTERVAL_MS", 2000); err != nil {
		return c, err
	}
	if c.PLCClockTimeout, err = duration("PLC_CLOCK_TIMEOUT_MS", 1500); err != nil {
		return c, err
	}
	return c, nil
}

// Logger builds a JSON slog logger for the configured level.
func (c Config) Logger() *slog.Logger {
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(c.LogLevel)); err != nil {
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}

func get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func duration(key string, defMS int) (time.Duration, error) {
	n, err := intVal(key, defMS, 1)
	if err != nil {
		return 0, err
	}
	return time.Duration(n) * time.Millisecond, nil
}

func intVal(key string, def, min int) (int, error) {
	raw := get(key, strconv.Itoa(def))
	n, err := strconv.Atoi(raw)
	if err != nil || n < min {
		return 0, fmt.Errorf("config: %s must be an integer >= %d, got %q", key, min, raw)
	}
	return n, nil
}
