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
	"sync"
	"syscall"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/agent"
	"github.com/CleverXiugou/trade-pilot/internal/config"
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
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if len(os.Args) == 1 {
		if err := cfg.ValidateServer(); err != nil {
			return err
		}
	}
	data, err := store.Open(cfg.Database.URL)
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
				return data.SeedDemo(ctx, cfg.Bootstrap.DemoPassword)
			case "bootstrap-admin":
				email := store.NormalizeEmail(cfg.Bootstrap.PlatformAdminEmail)
				parsed, err := mail.ParseAddress(email)
				if err != nil || parsed.Address != email || parsed.Name != "" || len(email) > 254 {
					return errors.New("PLATFORM_ADMIN_EMAIL must be a valid email address")
				}
				return data.BootstrapPlatform(ctx, email, cfg.Bootstrap.PlatformAdminPassword)
			}
		}
		return errors.New("usage: tradepilot [seed-demo | bootstrap-admin]")
	}

	var assistant *agent.Agent
	if endpoint := cfg.Agent.URL; endpoint != "" {
		assistant, err = agent.New(data, endpoint, cfg.Agent.Model, cfg.Agent.APIKey)
		if err != nil {
			return err
		}
	}

	gin.SetMode(cfg.Server.GinMode)
	importWorkers := cfg.Import.Workers
	reminderAfter := cfg.Shipment.ReminderAfter
	reminderInterval := cfg.Shipment.ReminderInterval
	var shipping *shipment.Worker
	var redisClient *redis.Client
	if redisURL := cfg.Redis.URL; redisURL != "" {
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
	var importRedis *redis.Client
	if cfg.Import.RedisReservations {
		importRedis = redisClient
	}
	workerContext, stopWorkers := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { operations.RunImportsWithRedis(workerContext, data, importWorkers, importRedis) })
	workers.Go(func() { operations.RunReminders(workerContext, data, reminderAfter, reminderInterval) })
	if shipping != nil {
		workers.Go(func() { shipping.Run(workerContext) })
	}
	defer func() {
		stopWorkers()
		workers.Wait()
	}()
	address := cfg.Server.Address
	server := &http.Server{
		Addr: address, Handler: httpapi.New(data, assistant, redisClient),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second,
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	slog.Info("tradepilot listening", "address", address, "import_workers", importWorkers, "import_redis_reservations", importRedis != nil)

	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return server.Shutdown(shutdown)
	}
}
