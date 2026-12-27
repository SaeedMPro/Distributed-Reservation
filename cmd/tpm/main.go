// Command tpm runs the Transaction Processing Monitor (saga orchestrator).
package main

import (
	"context"
	"time"

	"travelsaga/internal/api"
	"travelsaga/internal/service"
	"travelsaga/internal/tpm"
)

func main() {
	addr := service.Init("tpm", ":8090")
	store, err := tpm.OpenStore(service.Env("DB_PATH", "data/tpm.db"))
	if err != nil {
		service.Fatal("open database", err)
	}
	defer store.Close()

	attempt := service.EnvDuration("ATTEMPT_TIMEOUT", 1500*time.Millisecond)
	clients := map[api.Service]*tpm.Client{
		api.Flight:     tpm.NewClient(api.Flight, service.Env("FLIGHT_URL", "http://127.0.0.1:8101"), attempt),
		api.Hotel:      tpm.NewClient(api.Hotel, service.Env("HOTEL_URL", "http://127.0.0.1:8102"), attempt),
		api.Conference: tpm.NewClient(api.Conference, service.Env("CONFERENCE_URL", "http://127.0.0.1:8103"), attempt),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	o := tpm.New(ctx, store, clients, tpm.Config{
		HoldDeadline: service.EnvDuration("HOLD_DEADLINE", 4*time.Second),
		RetryMin:     service.EnvDuration("RETRY_MIN", 100*time.Millisecond),
		RetryMax:     service.EnvDuration("RETRY_MAX", 3*time.Second),
	})
	if err := o.Recover(ctx); err != nil {
		service.Fatal("recovery", err)
	}
	service.Run(addr, o.Handler())
	cancel() // unfinished sagas stop here and resume at the next start
	o.Wait()
}
