package repository

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	openAIAccountHealthKeyPrefix         = "openai_account_health:"
	openAIAccountHealthCohortIndexPrefix = "openai_account_health_cohorts:"
	openAIAccountHealthMaxWindowSize     = 256
	openAIAccountHealthMaxCohorts        = 64
	// The longest validated health-circuit state is max cooldown (7 days)
	// plus lease fail-closed time (30 minutes). The monotonic revision only
	// needs to outlive that state, rather than every cohort for a fixed month.
	openAIAccountHealthRevisionTTL        = 7*24*time.Hour + 30*time.Minute
	openAIAccountHealthCohortIndexTTLLead = time.Hour
)

const (
	openAIAccountHealthScriptMissing = 0
	openAIAccountHealthScriptOK      = 1
	openAIAccountHealthScriptCorrupt = 2
)

const openAIAccountHealthScriptSource = `
	redis.replicate_commands()
	local samplesKey = KEYS[1]
	local stateKey = KEYS[2]
	local revisionKey = KEYS[3]
	local operation = ARGV[1]
	local maxSamples = tonumber(ARGV[2])
	local ttlMs = tonumber(ARGV[3])
	local encodedSample = ARGV[4]
	local revisionTTLms = tonumber(ARGV[5])
	local hardMaxSamples = tonumber(ARGV[6])

	local function response(status, revision, updatedAtMs, samples)
		local values = {status, revision, updatedAtMs}
		for _, sample in ipairs(samples) do table.insert(values, sample) end
		return values
	end

	local function nonNegativeDecimal(raw)
		if raw == false or raw == nil then return nil end
		local value = tostring(raw)
		if string.match(value, '^%d+$') == nil then return nil end
		value = string.gsub(value, '^0+', '')
		if value == '' then value = '0' end
		return value
	end

	local function positiveDecimal(raw)
		local value = nonNegativeDecimal(raw)
		if value == nil or value == '0' then return nil end
		return value
	end

	local function compareDecimal(left, right)
		if string.len(left) < string.len(right) then return -1 end
		if string.len(left) > string.len(right) then return 1 end
		if left < right then return -1 end
		if left > right then return 1 end
		return 0
	end

	local function maxDecimal(left, right)
		if compareDecimal(left, right) >= 0 then return left end
		return right
	end

	local function incrementDecimal(value)
		local digits = {}
		local carry = 1
		for index = string.len(value), 1, -1 do
			local digit = string.byte(value, index) - 48 + carry
			if digit >= 10 then
				digit = digit - 10
				carry = 1
			else
				carry = 0
			end
			digits[index] = string.char(48 + digit)
		end
		local resultValue = table.concat(digits)
		if carry == 1 then resultValue = '1' .. resultValue end
		return resultValue
	end

	local samplesType = redis.call('TYPE', samplesKey)['ok']
	local stateType = redis.call('TYPE', stateKey)['ok']
	if samplesType ~= 'none' and samplesType ~= 'list' then
		return response(2, 0, 0, {})
	end
	if stateType ~= 'none' and stateType ~= 'hash' then
		return response(2, 0, 0, {})
	end
	if (samplesType == 'none') ~= (stateType == 'none') then
		return response(2, 0, 0, {})
	end
	if hardMaxSamples == nil or hardMaxSamples < 1 or hardMaxSamples ~= math.floor(hardMaxSamples) then
		return response(2, 0, 0, {})
	end
	-- Normal writes keep this list at or below 256 entries. Check LLEN before
	-- LRANGE so corrupt/imported Redis data cannot make a health read allocate or
	-- return an attacker-sized result.
	if samplesType == 'list' and redis.call('LLEN', samplesKey) > hardMaxSamples then
		return response(2, 0, 0, {})
	end

	local revision = '0'
	local updatedAtMs = 0
	if stateType == 'hash' then
		local fields = redis.call('HMGET', stateKey, 'revision', 'updated_at_ms')
		revision = positiveDecimal(fields[1])
		updatedAtMs = tonumber(fields[2])
		if revision == nil or
			updatedAtMs == nil or updatedAtMs <= 0 or updatedAtMs ~= math.floor(updatedAtMs) then
			return response(2, 0, 0, {})
		end
	end

	if operation == 'get' then
		if stateType == 'none' then return response(0, 0, 0, {}) end
		return response(1, revision, updatedAtMs, redis.call('LRANGE', samplesKey, 0, -1))
	end

	if operation == 'record' then
		local now = redis.call('TIME')
		updatedAtMs = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
		local revisionType = redis.call('TYPE', revisionKey)['ok']
		if revisionType ~= 'none' and revisionType ~= 'string' then
			return response(2, 0, 0, {})
		end
		local persistedRevision = '0'
		if revisionType == 'string' then
			persistedRevision = positiveDecimal(redis.call('GET', revisionKey))
			if persistedRevision == nil then
				return response(2, 0, 0, {})
			end
		end
		-- A longer-lived monotonic key survives sample-window deletion/expiry.
		-- Redis microsecond time is also a generation floor for first creation.
		local microsText = tostring(now[2])
		while string.len(microsText) < 6 do microsText = '0' .. microsText end
		local generationFloor = tostring(now[1]) .. microsText
		local previousRevision = maxDecimal(revision, persistedRevision)
		revision = maxDecimal(incrementDecimal(previousRevision), generationFloor)
		redis.call('SET', revisionKey, revision, 'PX', revisionTTLms)
		redis.call('RPUSH', samplesKey, encodedSample)
		redis.call('LTRIM', samplesKey, -maxSamples, -1)
		redis.call('HSET', stateKey, 'revision', revision, 'updated_at_ms', updatedAtMs)
		redis.call('PEXPIRE', samplesKey, ttlMs)
		redis.call('PEXPIRE', stateKey, ttlMs)
		return response(1, revision, updatedAtMs, redis.call('LRANGE', samplesKey, 0, -1))
	end

	return response(2, 0, 0, {})
`

var openAIAccountHealthScript = redis.NewScript(openAIAccountHealthScriptSource)

var openAIAccountHealthCohortAdmissionScript = redis.NewScript(`
	redis.replicate_commands()
	local key = KEYS[1]
	local cohortDigest = ARGV[1]
	local maxCohorts = tonumber(ARGV[2])
	local memberTTLms = tonumber(ARGV[3])
	local indexTTLms = tonumber(ARGV[4])
	local now = redis.call('TIME')
	local nowMs = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
	local expiresAtMs = nowMs + memberTTLms

	-- Upgrade the bounded legacy set in place. Its cardinality was already
	-- capped, but verify that invariant before SMEMBERS so corrupt or manually
	-- imported data cannot turn one admission into an unbounded Lua scan.
	local keyType = redis.call('TYPE', key)['ok']
	if keyType == 'set' then
		if redis.call('SCARD', key) > maxCohorts then
			return redis.error_reply('oversized legacy openai account health cohort index')
		end
		local members = redis.call('SMEMBERS', key)
		redis.call('DEL', key)
		for _, member in ipairs(members) do
			redis.call('ZADD', key, expiresAtMs, member)
		end
	elseif keyType ~= 'none' and keyType ~= 'zset' then
		return redis.error_reply('invalid openai account health cohort index type')
	end

	-- Expiry is tracked per cohort. Recording one legitimate existing cohort
	-- must not keep unrelated attacker-created cohort slots alive forever.
	redis.call('ZREMRANGEBYSCORE', key, '-inf', nowMs)
	if redis.call('ZSCORE', key, cohortDigest) ~= false then
		redis.call('ZADD', key, expiresAtMs, cohortDigest)
		local currentTTL = redis.call('PTTL', key)
		if currentTTL < indexTTLms then redis.call('PEXPIRE', key, indexTTLms) end
		return 1
	end
	if redis.call('ZCARD', key) >= maxCohorts then
		local currentTTL = redis.call('PTTL', key)
		if currentTTL < indexTTLms then redis.call('PEXPIRE', key, indexTTLms) end
		return 0
	end
	redis.call('ZADD', key, expiresAtMs, cohortDigest)
	local currentTTL = redis.call('PTTL', key)
	if currentTTL < indexTTLms then redis.call('PEXPIRE', key, indexTTLms) end
	return 1
`)

func normalizeOpenAIAccountHealthCohort(cohort string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(cohort))
	if normalized == "" || len(normalized) > 256 {
		return "", service.ErrOpenAIAccountHealthInvalid
	}
	return normalized, nil
}

func openAIAccountHealthKeys(accountID int64, cohort string) (string, string, string) {
	digest := sha256.Sum256([]byte(cohort))
	slot := strconv.FormatInt(accountID, 10) + ":" + hex.EncodeToString(digest[:])
	base := openAIAccountHealthKeyPrefix + "{" + slot + "}:"
	return base + "samples", base + "state", base + "revision"
}

func openAIAccountHealthCohortIndexKey(accountID int64) string {
	return openAIAccountHealthCohortIndexPrefix + strconv.FormatInt(accountID, 10)
}

func (c *gatewayCache) admitOpenAIAccountHealthCohort(ctx context.Context, accountID int64, cohort string, retentionTTL time.Duration) (bool, error) {
	if c == nil || c.rdb == nil || accountID <= 0 || cohort == "" || retentionTTL <= 0 {
		return false, service.ErrOpenAIAccountHealthInvalid
	}
	digest := sha256.Sum256([]byte(cohort))
	indexTTL := retentionTTL
	if retentionTTL <= time.Duration(1<<63-1)-openAIAccountHealthCohortIndexTTLLead {
		indexTTL += openAIAccountHealthCohortIndexTTLLead
	}
	result, err := openAIAccountHealthCohortAdmissionScript.Run(
		ctx,
		c.rdb,
		[]string{openAIAccountHealthCohortIndexKey(accountID)},
		hex.EncodeToString(digest[:]),
		openAIAccountHealthMaxCohorts,
		retentionTTL.Milliseconds(),
		indexTTL.Milliseconds(),
	).Int64()
	if err != nil {
		return false, err
	}
	return result == 1, nil
}

func validateOpenAIAccountHealthScope(accountID int64, cohort string) (string, error) {
	if accountID <= 0 {
		return "", service.ErrOpenAIAccountHealthInvalid
	}
	return normalizeOpenAIAccountHealthCohort(cohort)
}

func redisScriptStringAt(result any, index int) (string, error) {
	values, ok := result.([]any)
	if !ok {
		return "", fmt.Errorf("expected redis script array, got %T", result)
	}
	if index < 0 || index >= len(values) {
		return "", fmt.Errorf("redis script array missing index %d", index)
	}
	switch value := values[index].(type) {
	case string:
		return value, nil
	case []byte:
		return string(value), nil
	default:
		return "", fmt.Errorf("unexpected redis script string %T", value)
	}
}

func decodeOpenAIAccountHealthSample(encoded string) (service.OpenAIAccountHealthSample, error) {
	decoder := json.NewDecoder(bytes.NewBufferString(encoded))
	decoder.DisallowUnknownFields()
	var sample service.OpenAIAccountHealthSample
	if err := decoder.Decode(&sample); err != nil {
		return service.OpenAIAccountHealthSample{}, err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return service.OpenAIAccountHealthSample{}, errors.New("trailing JSON data")
	}
	if !sample.Valid() {
		return service.OpenAIAccountHealthSample{}, service.ErrOpenAIAccountHealthCorrupt
	}
	return sample, nil
}

func parseOpenAIAccountHealthWindow(
	result any,
	accountID int64,
	cohort string,
) (service.OpenAIAccountHealthWindow, error) {
	status, err := redisScriptInt64At(result, 0)
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, fmt.Errorf("parse openai account health status: %w", err)
	}
	switch status {
	case openAIAccountHealthScriptMissing:
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthNotFound
	case openAIAccountHealthScriptCorrupt:
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthCorrupt
	case openAIAccountHealthScriptOK:
	default:
		return service.OpenAIAccountHealthWindow{}, fmt.Errorf("unexpected openai account health status %d", status)
	}

	revision, err := redisScriptInt64At(result, 1)
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, fmt.Errorf("parse openai account health revision: %w", err)
	}
	updatedAtMs, err := redisScriptInt64At(result, 2)
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, fmt.Errorf("parse openai account health update time: %w", err)
	}
	if revision <= 0 || updatedAtMs <= 0 {
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthCorrupt
	}

	values, ok := result.([]any)
	if !ok || len(values) <= 3 {
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthCorrupt
	}
	samples := make([]service.OpenAIAccountHealthSample, 0, len(values)-3)
	for index := 3; index < len(values); index++ {
		encoded, parseErr := redisScriptStringAt(result, index)
		if parseErr != nil {
			return service.OpenAIAccountHealthWindow{}, fmt.Errorf("%w: sample %d: %v", service.ErrOpenAIAccountHealthCorrupt, index-3, parseErr)
		}
		sample, decodeErr := decodeOpenAIAccountHealthSample(encoded)
		if decodeErr != nil {
			return service.OpenAIAccountHealthWindow{}, fmt.Errorf("%w: sample %d: %v", service.ErrOpenAIAccountHealthCorrupt, index-3, decodeErr)
		}
		samples = append(samples, sample)
	}
	return service.OpenAIAccountHealthWindow{
		AccountID: accountID,
		Cohort:    cohort,
		State: service.OpenAIAccountHealthState{
			Revision:           revision,
			UpdatedAtUnixMilli: updatedAtMs,
		},
		Samples: samples,
	}, nil
}

func (c *gatewayCache) RecordOpenAIAccountHealthSample(
	ctx context.Context,
	accountID int64,
	cohort string,
	sample service.OpenAIAccountHealthSample,
	maxSamples int,
	ttl time.Duration,
) (service.OpenAIAccountHealthWindow, error) {
	normalizedCohort, err := validateOpenAIAccountHealthScope(accountID, cohort)
	if err != nil || c == nil || c.rdb == nil || !sample.Valid() || maxSamples <= 0 || maxSamples > openAIAccountHealthMaxWindowSize || ttl.Milliseconds() <= 0 {
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthInvalid
	}
	encoded, err := json.Marshal(sample)
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, err
	}
	revisionTTL := ttl
	if revisionTTL < openAIAccountHealthRevisionTTL {
		revisionTTL = openAIAccountHealthRevisionTTL
	}
	admitted, err := c.admitOpenAIAccountHealthCohort(ctx, accountID, normalizedCohort, revisionTTL)
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, err
	}
	if !admitted {
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthCohortLimit
	}
	samplesKey, stateKey, revisionKey := openAIAccountHealthKeys(accountID, normalizedCohort)
	result, err := openAIAccountHealthScript.Run(
		ctx,
		c.rdb,
		[]string{samplesKey, stateKey, revisionKey},
		"record",
		maxSamples,
		ttl.Milliseconds(),
		string(encoded),
		revisionTTL.Milliseconds(),
		openAIAccountHealthMaxWindowSize,
	).Result()
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, err
	}
	return parseOpenAIAccountHealthWindow(result, accountID, normalizedCohort)
}

func (c *gatewayCache) GetOpenAIAccountHealthWindow(ctx context.Context, accountID int64, cohort string) (service.OpenAIAccountHealthWindow, error) {
	normalizedCohort, err := validateOpenAIAccountHealthScope(accountID, cohort)
	if err != nil || c == nil || c.rdb == nil {
		return service.OpenAIAccountHealthWindow{}, service.ErrOpenAIAccountHealthInvalid
	}
	samplesKey, stateKey, revisionKey := openAIAccountHealthKeys(accountID, normalizedCohort)
	result, err := openAIAccountHealthScript.Run(
		ctx,
		c.rdb,
		[]string{samplesKey, stateKey, revisionKey},
		"get",
		0,
		0,
		"",
		0,
		openAIAccountHealthMaxWindowSize,
	).Result()
	if err != nil {
		return service.OpenAIAccountHealthWindow{}, err
	}
	return parseOpenAIAccountHealthWindow(result, accountID, normalizedCohort)
}

func (c *gatewayCache) GetOpenAIAccountHealthWindows(
	ctx context.Context,
	accountIDs []int64,
	cohort string,
) (map[int64]service.OpenAIAccountHealthWindow, error) {
	normalizedCohort, err := normalizeOpenAIAccountHealthCohort(cohort)
	if err != nil || c == nil || c.rdb == nil {
		return nil, service.ErrOpenAIAccountHealthInvalid
	}
	if len(accountIDs) == 0 {
		return map[int64]service.OpenAIAccountHealthWindow{}, nil
	}

	pipe := c.rdb.Pipeline()
	type healthWindowCommand struct {
		accountID int64
		cmd       *redis.Cmd
	}
	commands := make([]healthWindowCommand, 0, len(accountIDs))
	seen := make(map[int64]struct{}, len(accountIDs))
	for _, accountID := range accountIDs {
		if accountID <= 0 {
			return nil, service.ErrOpenAIAccountHealthInvalid
		}
		if _, exists := seen[accountID]; exists {
			continue
		}
		seen[accountID] = struct{}{}
		samplesKey, stateKey, revisionKey := openAIAccountHealthKeys(accountID, normalizedCohort)
		commands = append(commands, healthWindowCommand{
			accountID: accountID,
			// Use EVAL directly so a cold script cache does not turn one pipelined
			// batch into per-command EVALSHA/NOSCRIPT fallback round-trips.
			cmd: pipe.Eval(ctx, openAIAccountHealthScriptSource, []string{samplesKey, stateKey, revisionKey}, "get", 0, 0, "", 0, openAIAccountHealthMaxWindowSize),
		})
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, err
	}

	windows := make(map[int64]service.OpenAIAccountHealthWindow, len(commands))
	var parseErrors []error
	for _, command := range commands {
		result, commandErr := command.cmd.Result()
		if commandErr != nil {
			parseErrors = append(parseErrors, commandErr)
			continue
		}
		window, parseErr := parseOpenAIAccountHealthWindow(result, command.accountID, normalizedCohort)
		if errors.Is(parseErr, service.ErrOpenAIAccountHealthNotFound) {
			continue
		}
		if parseErr != nil {
			parseErrors = append(parseErrors, parseErr)
			continue
		}
		windows[command.accountID] = window
	}
	return windows, errors.Join(parseErrors...)
}

func (c *gatewayCache) DeleteOpenAIAccountHealthWindow(ctx context.Context, accountID int64, cohort string) error {
	normalizedCohort, err := validateOpenAIAccountHealthScope(accountID, cohort)
	if err != nil || c == nil || c.rdb == nil {
		return service.ErrOpenAIAccountHealthInvalid
	}
	samplesKey, stateKey, _ := openAIAccountHealthKeys(accountID, normalizedCohort)
	return c.rdb.Del(ctx, samplesKey, stateKey).Err()
}

var _ service.OpenAIAccountHealthStore = (*gatewayCache)(nil)
var _ service.OpenAIAccountHealthBatchStore = (*gatewayCache)(nil)
