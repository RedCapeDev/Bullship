package main

import (
	"log"
	"net/http"

	_ "modernc.org/sqlite"
)

func main() {
	cfg := configFromEnv()
	app, err := newApp(cfg)
	if err != nil {
		log.Fatal(err)
	}
	log.Println("listening on", cfg.Addr)
	log.Fatal(http.ListenAndServe(cfg.Addr, app.Handler()))
}
