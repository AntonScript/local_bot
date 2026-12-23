package main

import (
	_ "embed"
	"log"

	"local_bot/internal/bot"
)

//go:embed config.example.json
var restoreDefaults []byte

func main() {
	if err := bot.Run(restoreDefaults); err != nil {
		log.Fatal(err)
	}
}
