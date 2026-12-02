package config

import (
	"log/slog"
	"testing"
)

func TestLoad(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	c, err := Load(getenv)
	if err != nil || c.DatabasePath != "arrumarr.db" || c.LogLevel != slog.LevelInfo {
		t.Errorf("defaults = %+v, %v", c, err)
	}
	env["DATABASE_PATH"], env["LOG_LEVEL"] = "/data/arrumarr.db", "debug"
	if c, err := Load(getenv); err != nil || c.DatabasePath != "/data/arrumarr.db" || c.LogLevel != slog.LevelDebug {
		t.Errorf("config = %+v, %v", c, err)
	}
	env["LOG_LEVEL"] = "loud"
	if _, err := Load(getenv); err == nil {
		t.Error("an invalid level was taken")
	}
}
