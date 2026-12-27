// Command hotel runs the independent hotel reservation server.
package main

import (
	"travelsaga/internal/hotel"
	"travelsaga/internal/participant"
	"travelsaga/internal/service"
)

func main() {
	participant.Main(hotel.Domain{Rooms: service.EnvInt("SEED_CAPACITY", 15)}, ":8102")
}
