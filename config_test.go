package main

import (
	"slices"
	"testing"
)

func TestConfigFromEnv(t *testing.T) {
	t.Setenv("BULLSHIP_DB", "")
	t.Setenv("BULLSHIP_ADDR", "")
	if c := configFromEnv(); c.DBPath != "bullship.db" || c.Addr != ":8080" {
		t.Fatalf("defaults: %+v", c)
	}
	t.Setenv("BULLSHIP_DB", "/tmp/x.db")
	t.Setenv("BULLSHIP_ADDR", ":9")
	if c := configFromEnv(); c.DBPath != "/tmp/x.db" || c.Addr != ":9" {
		t.Fatalf("env: %+v", c)
	}
}

func TestConfigFromEnvAuth(t *testing.T) {
	t.Setenv("BULLSHIP_ADMIN_TOKEN", "tok")
	t.Setenv("BULLSHIP_CORS_ORIGINS", " https://a.example, ,https://b.example ")
	c := configFromEnv()
	if c.AdminToken != "tok" || !slices.Equal(c.CORSOrigins, []string{"https://a.example", "https://b.example"}) {
		t.Fatalf("%+v", c)
	}
}
