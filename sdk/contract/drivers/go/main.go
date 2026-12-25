package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	bullship "github.com/redcapedev/bullship/sdk/go"
)

type command struct {
	Op          string          `json:"op"`
	URL         string          `json:"url"`
	Key         string          `json:"key"`
	Env         string          `json:"env"`
	Context     map[string]any  `json:"context"`
	ReconnectMs int             `json:"reconnectMs"`
	TimeoutMs   int             `json:"timeoutMs"`
	Flag        string          `json:"flag"`
	Fallback    json.RawMessage `json:"fallback"`
}

func main() {
	var client *bullship.Client
	var attributes map[string]any
	run := func(c command) (any, error) {
		switch c.Op {
		case "new":
			attributes = c.Context
			created, err := bullship.New(context.Background(), bullship.Options{
				URL: c.URL, Key: c.Key, Env: c.Env,
				PollInterval: time.Duration(c.ReconnectMs) * time.Millisecond,
				OnError:      func(err error) { fmt.Fprintln(os.Stderr, err) },
			})
			client = created
			return nil, err
		case "ready":
			select {
			case <-client.Ready():
				return nil, nil
			case <-time.After(time.Duration(c.TimeoutMs) * time.Millisecond):
				return nil, fmt.Errorf("not ready after %d ms", c.TimeoutMs)
			}
		case "enabled":
			return client.Bool(c.Flag, attributes, false), nil
		case "value":
			if v, _, ok := client.Value(c.Flag, attributes); ok {
				return v, nil
			}
			return c.Fallback, nil
		case "close":
			return nil, client.Close()
		}
		return nil, fmt.Errorf("unknown command %q", c.Op)
	}
	commands, answers := json.NewDecoder(bufio.NewReader(os.Stdin)), json.NewEncoder(os.Stdout)
	for {
		var c command
		if commands.Decode(&c) != nil {
			return
		}
		value, err := run(c)
		answer := map[string]any{"value": value}
		if err != nil {
			answer = map[string]any{"error": err.Error()}
		}
		if answers.Encode(answer) != nil {
			return
		}
	}
}
