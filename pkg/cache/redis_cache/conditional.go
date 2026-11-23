package redis_cache

import (
	"context"
	"encoding/binary"
	"go.uber.org/zap"
	"time"
)

const touchScript = `
redis.replicate_commands()
local old = redis.call('GET', KEYS[1])
if not old or #old < 16 then return 0 end
local ttl = redis.call('PTTL', KEYS[1])
if ttl <= 0 then return 0 end
local expires = 0
for i = 9, 16 do
    expires = expires * 256 + string.byte(old, i)
    if expires > 9007199254740 then return 0 end
end
local now = redis.call('TIME')
if expires <= tonumber(now[1]) then return 0 end

local target = tonumber(ARGV[2])
if target <= expires then return 1 end
local newttl = (target - tonumber(now[1])) * 1000 - math.floor(tonumber(now[2]) / 1000)
if newttl <= 0 then return 0 end
local result = redis.call('SET', KEYS[1], string.sub(old, 1, 8) .. ARGV[1] .. string.sub(old, 17), 'PX', newttl, 'XX')
if result then return 1 else return 0 end
`

const replaceScript = `
redis.replicate_commands()
local old = redis.call('GET', KEYS[1])
if not old or #old < 16 then return 0 end
local ttl = redis.call('PTTL', KEYS[1])
if ttl <= 0 then return 0 end
local expires = 0
for i = 9, 16 do
    expires = expires * 256 + string.byte(old, i)
    if expires > 9007199254740 then return 0 end
end
local now = redis.call('TIME')
if expires <= tonumber(now[1]) then return 0 end

if string.sub(old, 1, 8) ~= ARGV[1] or string.sub(old, 17) ~= ARGV[2] then
    return 0
end
local result = redis.call('SET', KEYS[1], ARGV[3] .. string.sub(old, 9, 16) .. ARGV[4], 'PX', ttl, 'XX')
if result then return 1 else return 0 end
`

const storeScript = `
redis.replicate_commands()
local now = redis.call('TIME')
local target = tonumber(ARGV[4])
local expiration = ARGV[3]
local ttl = (target - tonumber(now[1])) * 1000 - math.floor(tonumber(now[2]) / 1000)
local old = redis.call('GET', KEYS[1])
if old and #old >= 16 then
    local oldttl = redis.call('PTTL', KEYS[1])
    if oldttl > 0 then
        local expires = 0
        for i = 9, 16 do
            expires = expires * 256 + string.byte(old, i)
            if expires > 9007199254740 then break end
        end
        if expires <= 9007199254740 and expires > tonumber(now[1]) then
            if expires > target then
                target = expires
                expiration = string.sub(old, 9, 16)
            end
            ttl = math.max(ttl, oldttl)
        end
    end
end
if target <= tonumber(now[1]) or ttl <= 0 then return 0 end
local result = redis.call('SET', KEYS[1], ARGV[1] .. expiration .. ARGV[2], 'PX', ttl)
if result then return 1 else return 0 end
`

func redisTime(t time.Time) []byte {
	return binary.BigEndian.AppendUint64(nil, uint64(t.Unix()))
}
func (r *RedisCache) evalConditionalUpdate(operation, script, key string, args ...any) bool {
	if r.disabled() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), r.opts.ClientTimeout)
	defer cancel()
	n, err := r.opts.Client.Eval(ctx, script, []string{key}, args...).Int()
	if err != nil {
		r.opts.Logger.Warn(operation, zap.Error(err))
		r.disableClient()
		return false
	}
	return n == 1
}
func (r *RedisCache) TouchExpiration(key string, deadline time.Time) bool {
	return r.evalConditionalUpdate("redis touch expiration", touchScript, key, redisTime(deadline), deadline.Unix())
}
func (r *RedisCache) ReplacePreservingExpiration(key string, old []byte, oldTime time.Time, value []byte, stored time.Time) bool {
	return r.evalConditionalUpdate("redis replace preserving expiration", replaceScript, key, redisTime(oldTime), old, redisTime(stored), value)
}
func (r *RedisCache) StoreForAccess(key string, value []byte, stored, expires time.Time) bool {
	return r.evalConditionalUpdate("redis store for access", storeScript, key, redisTime(stored), value, redisTime(expires), expires.Unix())
}
