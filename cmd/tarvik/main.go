package main

import (
	"github.com/redhat-et/tarvik/internal/cmd"

	// Register LLM provider implementations
	_ "github.com/redhat-et/tarvik/internal/anthropic"
	_ "github.com/redhat-et/tarvik/internal/openai"
)

func main() {
	cmd.Execute()
}
