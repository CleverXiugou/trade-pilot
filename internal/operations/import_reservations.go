package operations

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/CleverXiugou/trade-pilot/internal/store"
	"github.com/redis/go-redis/v9"
)

// Holds are short-lived hints for import workers. PostgreSQL checks live stock at commit.
var holdImportStock = redis.NewScript(`
local time = redis.call('TIME')
local now = tonumber(time[1]) * 1000 + math.floor(tonumber(time[2]) / 1000)
local expired = redis.call('ZRANGEBYSCORE', KEYS[2], '-inf', now)
for _, token in ipairs(expired) do
    redis.call('HDEL', KEYS[1], token)
end
redis.call('ZREMRANGEBYSCORE', KEYS[2], '-inf', now)
if redis.call('HEXISTS', KEYS[1], ARGV[1]) == 1 then return 1 end

local held = {}
for _, payload in ipairs(redis.call('HVALS', KEYS[1])) do
    for sku, demand in pairs(cjson.decode(payload)) do
        held[sku] = (held[sku] or 0) + demand.quantity
    end
end
for sku, demand in pairs(cjson.decode(ARGV[2])) do
    if demand.available - (held[sku] or 0) < demand.quantity then return 0 end
end
local ttl = tonumber(ARGV[3])
redis.call('HSET', KEYS[1], ARGV[1], ARGV[2])
redis.call('ZADD', KEYS[2], now + ttl, ARGV[1])
redis.call('PEXPIRE', KEYS[1], ttl * 2)
redis.call('PEXPIRE', KEYS[2], ttl * 2)
return 1
`)

var releaseImportStock = redis.NewScript(`
redis.call('HDEL', KEYS[1], ARGV[1])
return redis.call('ZREM', KEYS[2], ARGV[1])
`)

func reserveImportStock(ctx context.Context, client *redis.Client, batch store.ImportBatch) func() {
	noop := func() {}
	if client == nil {
		return noop
	}
	payload, err := json.Marshal(batch.Stock)
	if err != nil {
		slog.Warn("could not encode import inventory reservation", "error", err)
		return noop
	}
	prefix := fmt.Sprintf("tradepilot:import:{%d}:reservation:", batch.TenantID)
	keys := []string{prefix + "holds", prefix + "expires"}
	token := rand.Text()
	reserve, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	accepted, err := holdImportStock.Run(reserve, client, keys, token, payload, 15000).Int()
	if err != nil {
		slog.Debug("Redis reservation unavailable; checking stock in PostgreSQL", "error", err)
	}
	if accepted == 0 && err == nil {
		return noop
	}
	// If a Redis response was lost after the hold, releasing by token is still safe.
	return func() {
		release, stop := context.WithTimeout(context.WithoutCancel(ctx), 300*time.Millisecond)
		defer stop()
		if err := releaseImportStock.Run(release, client, keys, token).Err(); err != nil {
			slog.Debug("import inventory reservation will expire", "error", err)
		}
	}
}
