package main

import (
	"os"
	"strings"
)

type Config struct {
	DBPath      string
	Addr        string
	AdminToken  string
	CORSOrigins []string
}

func configFromEnv() Config {
	c := Config{
		DBPath:     os.Getenv("BULLSHIP_DB"),
		Addr:       os.Getenv("BULLSHIP_ADDR"),
		AdminToken: os.Getenv("BULLSHIP_ADMIN_TOKEN"),
	}
	if c.DBPath == "" {
		c.DBPath = "bullship.db"
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	for _, o := range strings.Split(os.Getenv("BULLSHIP_CORS_ORIGINS"), ",") {
		o = strings.TrimSpace(o)
		if o != "" {
			c.CORSOrigins = append(c.CORSOrigins, o)
		}
	}
	return c
}
