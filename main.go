package main

import (
	"log"

	"github.com/egoist/mygo"
)

func main() {
	// Phase 1 verifies the framework module and frozen contracts compile. The
	// application composition root is wired in Phase 4.
	log.Printf("OpenKara foundation ready with MyGo %s", mygo.Version)
}
