package config

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	DatabaseURL     string
	LogLevel        string
	ShutdownTimeout time.Duration
	SMS             SMSConfig
	TM              TMConfig
}

type SMSConfig struct {
	Send     SMSPollerConfig
	Delivery SMSDeliveryConfig
}

type SMSPollerConfig struct {
	Enabled      bool
	Interval     time.Duration
	MaxAge       time.Duration
	BatchSize    int
	ErrorBackoff time.Duration
}

type SMSDeliveryConfig struct {
	Enabled        bool
	Interval       time.Duration
	BatchSize      int
	CheckChunkSize int
}

type TMConfig struct {
	Send               TMPollerConfig
	CallbackTimeout    time.Duration
	DefaultCallbackKey string
	Proxy              TMProxyConfig
}

type TMPollerConfig struct {
	Enabled   bool
	Interval  time.Duration
	MaxAge    time.Duration
	BatchSize int
}

type TMProxyConfig struct {
	Address  string
	Username string
	Password string
}

func Load() (*Config, error) {
	_ = godotenv.Load()

	cfg := &Config{
		DatabaseURL:     requireEnv("NOTIFIER_DATABASE_URL"),
		LogLevel:        getEnv("NOTIFIER_LOG_LEVEL", "info"),
		ShutdownTimeout: getDuration("NOTIFIER_SHUTDOWN_TIMEOUT", 10*time.Second),
		SMS: SMSConfig{
			Send: SMSPollerConfig{
				Enabled:      getBool("NOTIFIER_SMS_SEND_ENABLED", true),
				Interval:     getDuration("NOTIFIER_SMS_SEND_INTERVAL", 10*time.Second),
				MaxAge:       getDuration("NOTIFIER_SMS_SEND_MAX_AGE", 15*time.Minute),
				BatchSize:    getInt("NOTIFIER_SMS_SEND_BATCH_SIZE", 100),
				ErrorBackoff: getDuration("NOTIFIER_SMS_SEND_ERROR_BACKOFF", 1*time.Second),
			},
			Delivery: SMSDeliveryConfig{
				Enabled:        getBool("NOTIFIER_SMS_DELIVERY_ENABLED", true),
				Interval:       getDuration("NOTIFIER_SMS_DELIVERY_INTERVAL", 1*time.Minute),
				BatchSize:      getInt("NOTIFIER_SMS_DELIVERY_BATCH_SIZE", 100),
				CheckChunkSize: getInt("NOTIFIER_SMS_DELIVERY_CHECK_CHUNK_SIZE", 20),
			},
		},
		TM: TMConfig{
			Send: TMPollerConfig{
				Enabled:   getBool("NOTIFIER_TM_SEND_ENABLED", true),
				Interval:  getDuration("NOTIFIER_TM_SEND_INTERVAL", 10*time.Second),
				MaxAge:    getDuration("NOTIFIER_TM_SEND_MAX_AGE", 15*time.Minute),
				BatchSize: getInt("NOTIFIER_TM_SEND_BATCH_SIZE", 100),
			},
			CallbackTimeout:    getDuration("NOTIFIER_TM_CALLBACK_TIMEOUT", 5*time.Second),
			DefaultCallbackKey: getEnv("NOTIFIER_TM_CALLBACK_KEY", ""),
			Proxy: TMProxyConfig{
				Address:  getEnv("NOTIFIER_TM_PROXY_ADDRESS", ""),
				Username: getEnv("NOTIFIER_TM_PROXY_USERNAME", ""),
				Password: getEnv("NOTIFIER_TM_PROXY_PASSWORD", ""),
			},
		},
	}

	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("NOTIFIER_DATABASE_URL is required")
	}
	if cfg.SMS.Send.BatchSize <= 0 {
		return nil, fmt.Errorf("NOTIFIER_SMS_SEND_BATCH_SIZE must be > 0")
	}
	if cfg.SMS.Delivery.BatchSize <= 0 {
		return nil, fmt.Errorf("NOTIFIER_SMS_DELIVERY_BATCH_SIZE must be > 0")
	}
	if cfg.SMS.Delivery.CheckChunkSize <= 0 {
		return nil, fmt.Errorf("NOTIFIER_SMS_DELIVERY_CHECK_CHUNK_SIZE must be > 0")
	}
	if cfg.TM.Send.BatchSize <= 0 {
		return nil, fmt.Errorf("NOTIFIER_TM_SEND_BATCH_SIZE must be > 0")
	}

	return cfg, nil
}

func NewLogger(level string) *slog.Logger {
	var slogLevel slog.Level
	switch strings.ToLower(level) {
	case "debug":
		slogLevel = slog.LevelDebug
	case "warn":
		slogLevel = slog.LevelWarn
	case "error":
		slogLevel = slog.LevelError
	default:
		slogLevel = slog.LevelInfo
	}

	handler := slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slogLevel})
	return slog.New(handler)
}

func requireEnv(key string) string {
	return strings.TrimSpace(os.Getenv(key))
}

func getEnv(key string, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func getBool(key string, fallback bool) bool {
	value := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
	if value == "" {
		return fallback
	}
	switch value {
	case "1", "true", "yes", "y", "on":
		return true
	case "0", "false", "no", "n", "off":
		return false
	default:
		return fallback
	}
}

func getInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	var parsed int
	_, err := fmt.Sscanf(value, "%d", &parsed)
	if err != nil {
		return fallback
	}
	return parsed
}

func getDuration(key string, fallback time.Duration) time.Duration {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(value)
	if err != nil {
		return fallback
	}
	return parsed
}
