package config

import (
	"os"
)

type Config struct {
	Port string
}

func Load() (Config, error) {
	cfg := Config{
		Port: getenv("PORT", "8080"),
	}
	return cfg, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
