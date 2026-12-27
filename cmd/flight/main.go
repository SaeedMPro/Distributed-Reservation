// Command flight runs the independent flight reservation server.
package main

import (
	"travelsaga/internal/flight"
	"travelsaga/internal/participant"
	"travelsaga/internal/service"
)

func main() {
	participant.Main(flight.Domain{Seats: service.EnvInt("SEED_CAPACITY", 20)}, ":8101")
}
