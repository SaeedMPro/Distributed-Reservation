// Command conference runs the independent conference reservation server.
package main

import (
	"travelsaga/internal/conference"
	"travelsaga/internal/participant"
	"travelsaga/internal/service"
)

func main() {
	participant.Main(conference.Domain{Tickets: service.EnvInt("SEED_CAPACITY", 50)}, ":8103")
}
