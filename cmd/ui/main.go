// Command ui serves the Persian web interface.
package main

import (
	"net/http"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/service"
	"travelsaga/internal/tpm"
	"travelsaga/internal/ui"
)

func main() {
	addr := service.Init("ui", ":8080")
	s := &ui.Server{TPM: service.Env("TPM_URL", "http://127.0.0.1:8090"), HTTP: &http.Client{}}
	if service.EnvBool("DEMO_MODE") {
		s.Servers = map[api.Service]*tpm.Client{
			api.Flight:     tpm.NewClient(api.Flight, service.Env("FLIGHT_URL", "http://127.0.0.1:8101"), 2*time.Second),
			api.Hotel:      tpm.NewClient(api.Hotel, service.Env("HOTEL_URL", "http://127.0.0.1:8102"), 2*time.Second),
			api.Conference: tpm.NewClient(api.Conference, service.Env("CONFERENCE_URL", "http://127.0.0.1:8103"), 2*time.Second),
		}
	}
	service.Run(addr, s.Handler())
}
