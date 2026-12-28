package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/mail"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/agent"
	"github.com/CleverXiugou/trade-pilot/internal/httpapi"
	"github.com/CleverXiugou/trade-pilot/internal/operations"
	"github.com/CleverXiugou/trade-pilot/internal/shipment"
	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

func main() {
	if err := run(); err != nil {
		slog.Error("tradepilot stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return errors.New("DATABASE_URL is required")
	}
	data, err := store.Open(dsn)
	if err != nil {
		return err
	}
	defer data.DB().Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = data.DB().PingContext(check)
	cancel()
	if err != nil {
		return fmt.Errorf("connect to PostgreSQL: %w", err)
	}

	if len(os.Args) > 1 {
		if len(os.Args) == 2 {
			switch os.Args[1] {
			case "seed-demo":
				return data.SeedDemo(ctx, os.Getenv("DEMO_PASSWORD"))
			case "bootstrap-admin":
				email := store.NormalizeEmail(os.Getenv("PLATFORM_ADMIN_EMAIL"))
				parsed, err := mail.ParseAddress(email)
				if err != nil || parsed.Address != email || parsed.Name != "" || len(email) > 254 {
					return errors.New("PLATFORM_ADMIN_EMAIL must be a valid email address")
				}
				return data.BootstrapPlatform(ctx, email, os.Getenv("PLATFORM_ADMIN_PASSWORD"))
			}
		}
		return errors.New("usage: tradepilot [seed-demo | bootstrap-admin]")
	}

	var assistant *agent.Agent
	if endpoint := os.Getenv("AGENT_URL"); endpoint != "" {
		assistant, err = agent.New(data, endpoint, os.Getenv("AGENT_MODEL"), os.Getenv("AGENT_API_KEY"))
		if err != nil {
			return err
		}
	}

	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}
	importWorkers := 4
	if value := os.Getenv("IMPORT_WORKERS"); value != "" {
		importWorkers, err = strconv.Atoi(value)
		if err != nil || importWorkers < 1 || importWorkers > 16 {
			return errors.New("IMPORT_WORKERS must be between 1 and 16")
		}
	}
	reminderAfter, err := durationSetting("SHIPMENT_REMINDER_AFTER", 24*time.Hour)
	if err != nil {
		return err
	}
	reminderInterval, err := durationSetting("SHIPMENT_REMINDER_INTERVAL", 15*time.Second)
	if err != nil {
		return err
	}
	var shipping *shipment.Worker
	var redisClient *redis.Client
	if redisURL := os.Getenv("REDIS_URL"); redisURL != "" {
		options, err := redis.ParseURL(redisURL)
		if err != nil {
			return fmt.Errorf("invalid REDIS_URL: %w", err)
		}
		options.ContextTimeoutEnabled = true
		options.MaxRetries = -1
		redisClient = redis.NewClient(options)
		defer redisClient.Close()
		shipping = shipment.New(data, redisClient, shipment.Stream, rand.Text(), 4)
	}
	workerContext, stopWorkers := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { operations.RunImports(workerContext, data, importWorkers) })
	workers.Go(func() { operations.RunReminders(workerContext, data, reminderAfter, reminderInterval) })
	if shipping != nil {
		workers.Go(func() { shipping.Run(workerContext) })
	}
	defer func() {
		stopWorkers()
		workers.Wait()
	}()
	address := os.Getenv("HTTP_ADDR")
	if address == "" {
		address = "127.0.0.1:8080"
	}
	server := &http.Server{
		Addr: address, Handler: httpapi.New(data, assistant, redisClient),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second,
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	slog.Info("tradepilot listening", "address", address)

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}

func durationSetting(name string, fallback time.Duration) (time.Duration, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil || duration < time.Second {
		return 0, fmt.Errorf("%s must be a duration of at least 1s", name)
	}
	return duration, nil
}
