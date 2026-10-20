package main

import "os"

type Config struct{ DBPath, Addr string }

func configFromEnv() Config {
	c := Config{DBPath: os.Getenv("BULLSHIP_DB"), Addr: os.Getenv("BULLSHIP_ADDR")}
	if c.DBPath == "" {
		c.DBPath = "bullship.db"
	}
	if c.Addr == "" {
		c.Addr = ":8080"
	}
	return c
}
