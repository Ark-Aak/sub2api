package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const (
	stickySessionV2Prefix         = "sticky_session_v2:"
	stickySessionGenerationPrefix = "sticky_session_v2_generation:"
	// The generation only needs to outlive the binding/migration state whose
	// stale CAS tokens it fences. runSessionBindingMutationWithOptions raises
	// this floor to every participating state TTL; keeping a fixed 30-day floor
	// amplified high-cardinality session retention far beyond the normal one-hour
	// sticky lifetime without protecting any still-live state.
	stickySessionBindingGenerationTTL = time.Hour
)

const (
	stickyBindingScriptMissing           = 0
	stickyBindingScriptOK                = 1
	stickyBindingScriptCorruptV2         = 2
	stickyBindingScriptCorruptLegacy     = 3
	stickyBindingScriptCorruptState      = 4
	stickyBindingScriptCorruptGeneration = 5
)

// stickySessionBindingScript owns the revisioned binding and scalar compatibility
// key. Active OpenAI commits additionally include migration state and the old
// session-hash alias, keeping all authoritative writes in one Redis transaction.
// This repository currently uses one Redis instance. The v2 hash is authoritative
// as soon as it exists.
var stickySessionBindingScript = redis.NewScript(`
	redis.replicate_commands()
	local v2Key = KEYS[1]
	local legacyKey = KEYS[2]
	local migrationKey = KEYS[3]
	local oldHashV2Key = KEYS[4]
	local oldHashLegacyKey = KEYS[5]
	local generationKey = KEYS[6]
	local oldHashGenerationKey = KEYS[7]
	local operation = ARGV[1]
	local expectedAccount = tonumber(ARGV[2])
	local expectedRevision = ARGV[3]
	local replacementAccount = tonumber(ARGV[4])
	local ttlMs = tonumber(ARGV[5])
	local recordMigration = tonumber(ARGV[6])
	local coldSamplesToSkip = tonumber(ARGV[7])
	local residenceMs = tonumber(ARGV[8])
	local cooldownMs = tonumber(ARGV[9])
	local stableBackupMs = tonumber(ARGV[10])
	local migrationTTLms = tonumber(ARGV[11])
	local mirrorOldHash = tonumber(ARGV[12])
	local oldHashTTLms = tonumber(ARGV[13])
	local generationTTLms = tonumber(ARGV[14])
	local healthCohort = ARGV[15]
	local cacheTelemetryPendingMs = tonumber(ARGV[16])

	local function result(status, applied, previousAccount, previousRevision, currentAccount, currentRevision, legacyConflict)
		return {status, applied, previousAccount, previousRevision, currentAccount, currentRevision, legacyConflict}
	end

	local function positiveInteger(raw)
		if raw == false or raw == nil then return nil end
		local value = tonumber(raw)
		if value == nil or value <= 0 or value ~= math.floor(value) then return nil end
		return value
	end

	local function nonNegativeInteger(raw)
		if raw == false or raw == nil then return nil end
		local value = tonumber(raw)
		if value == nil or value < 0 or value ~= math.floor(value) then return nil end
		return value
	end

	local function optionalNonNegativeInteger(raw)
		if raw == false or raw == nil then return 0 end
		return nonNegativeInteger(raw)
	end

	-- Redis Lua numbers are IEEE-754 doubles. Binding revisions are currently
	-- microsecond-sized int64 values, so keep them as canonical decimal strings
	-- for comparisons and writes instead of losing precision through tonumber.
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

	local function redisNow()
		local now = redis.call('TIME')
		local seconds = tonumber(now[1])
		local micros = tonumber(now[2])
		local microsText = tostring(now[2])
		while string.len(microsText) < 6 do microsText = '0' .. microsText end
		return seconds * 1000 + math.floor(micros / 1000), tostring(now[1]) .. microsText
	end

	local function readGeneration(key)
		local kind = redis.call('TYPE', key)['ok']
		if kind == 'none' then return nil end
		if kind ~= 'string' then return false end
		local value = positiveDecimal(redis.call('GET', key))
		if value == nil then return false end
		return value
	end

	local function preserveGeneration(key, revision, refreshTTL)
		local generation = readGeneration(key)
		if generation == false then return false end
		if generation == nil or compareDecimal(generation, revision) < 0 then
			generation = revision
			redis.call('SET', key, generation, 'PX', generationTTLms)
		elseif refreshTTL then
			redis.call('PEXPIRE', key, generationTTLms)
		end
		return generation
	end

	local function nextGeneration(key, currentRevision)
		currentRevision = nonNegativeDecimal(currentRevision or '0')
		if currentRevision == nil then return false end
		local generation = readGeneration(key)
		if generation == false then return false end
		if generation == nil then
			if currentRevision ~= nil and currentRevision ~= '0' then
				generation = incrementDecimal(currentRevision)
			else
				local _, nowGeneration = redisNow()
				generation = nowGeneration
			end
		else
			if currentRevision ~= nil and compareDecimal(generation, currentRevision) < 0 then
				generation = currentRevision
			end
			generation = incrementDecimal(generation)
		end
		redis.call('SET', key, generation, 'PX', generationTTLms)
		return generation
	end

	local function writeV2(key, account, revision, pttl)
		local updatedAtMs = redisNow()
		redis.call('HSET', key,
			'account_id', account,
			'revision', revision,
			'updated_at_ms', updatedAtMs)
		if pttl ~= -1 then
			-- PTTL may round a live key's final sub-millisecond lifetime to
			-- zero. Never turn that edge into a persistent v2 binding.
			if pttl < 1 then pttl = 1 end
			redis.call('PEXPIRE', key, pttl)
		end
	end

	local function readMigrationState()
		local kind = redis.call('TYPE', migrationKey)['ok']
		if kind == 'none' then return nil end
		if kind ~= 'hash' then return false end
		local values = redis.call('HMGET', migrationKey,
			'revision', 'current_account_id', 'previous_account_id',
			'preferred_source_account_id', 'preferred_backup_account_id',
			'migrated_at_ms', 'residence_until_ms', 'migration_cooldown_until_ms',
			'preferred_backup_until_ms', 'last_input_tokens', 'last_cached_tokens',
			'cache_observed_at_ms', 'binding_revision', 'cold_migration_samples_remaining',
			'health_cohort', 'cache_telemetry_pending_until_ms')
		local bindingRevision = nonNegativeDecimal(values[13] or '0')
		if bindingRevision == nil then return false end
		local state = {
			revision = positiveInteger(values[1]), currentAccount = positiveInteger(values[2]),
			previousAccount = nonNegativeInteger(values[3]), preferredSource = nonNegativeInteger(values[4]),
			preferredBackup = nonNegativeInteger(values[5]), migratedAt = nonNegativeInteger(values[6]),
			residenceUntil = nonNegativeInteger(values[7]), cooldownUntil = nonNegativeInteger(values[8]),
			preferredUntil = nonNegativeInteger(values[9]), inputTokens = nonNegativeInteger(values[10]),
			cachedTokens = nonNegativeInteger(values[11]), cacheObservedAt = nonNegativeInteger(values[12]),
			bindingRevision = bindingRevision,
			coldSamplesRemaining = optionalNonNegativeInteger(values[14]),
			healthCohort = values[15] or '',
			cacheTelemetryPendingUntil = optionalNonNegativeInteger(values[16])
		}
		for key, value in pairs(state) do
			if value == nil or (key == 'healthCohort' and type(value) ~= 'string') then return false end
		end
		return state
	end

	local function emptyMigrationState(account)
		return {
			revision = 1, bindingRevision = '0', currentAccount = account, previousAccount = 0,
			preferredSource = 0, preferredBackup = 0, migratedAt = 0,
			residenceUntil = 0, cooldownUntil = 0, preferredUntil = 0,
			inputTokens = 0, cachedTokens = 0, cacheObservedAt = 0,
			healthCohort = '', cacheTelemetryPendingUntil = 0,
			coldSamplesRemaining = 0
		}
	end

	local function writeMigrationState(state)
		redis.call('HSET', migrationKey,
			'revision', state.revision,
			'binding_revision', state.bindingRevision,
			'current_account_id', state.currentAccount,
			'previous_account_id', state.previousAccount,
			'preferred_source_account_id', state.preferredSource,
			'preferred_backup_account_id', state.preferredBackup,
			'migrated_at_ms', state.migratedAt,
			'residence_until_ms', state.residenceUntil,
			'migration_cooldown_until_ms', state.cooldownUntil,
			'preferred_backup_until_ms', state.preferredUntil,
			'last_input_tokens', state.inputTokens,
			'last_cached_tokens', state.cachedTokens,
			'cache_observed_at_ms', state.cacheObservedAt,
			'health_cohort', state.healthCohort,
			'cache_telemetry_pending_until_ms', state.cacheTelemetryPendingUntil,
			'cold_migration_samples_remaining', state.coldSamplesRemaining)
		redis.call('PEXPIRE', migrationKey, migrationTTLms)
	end

	local function applyMigrationTransition(state, previousAccount, currentAccount, bindingRevision)
		local nowMs = redisNow()
		if state ~= nil and state.currentAccount == currentAccount and state.bindingRevision == bindingRevision then
			state.revision = state.revision + 1
			state.healthCohort = healthCohort
			state.cacheTelemetryPendingUntil = nowMs + cacheTelemetryPendingMs
			writeMigrationState(state)
			return
		end
		-- Preserve residence/cooldown written by pre-binding-revision releases when
		-- an authoritative same-account refresh upgrades that state in place.
		if state ~= nil and state.currentAccount == currentAccount and
			state.bindingRevision == '0' and previousAccount == currentAccount then
			state.revision = state.revision + 1
			state.bindingRevision = bindingRevision
			state.healthCohort = healthCohort
			state.cacheTelemetryPendingUntil = nowMs + cacheTelemetryPendingMs
			writeMigrationState(state)
			return
		end
		if state == nil then
			state = emptyMigrationState(currentAccount)
		else
			state.revision = state.revision + 1
		end
		state.bindingRevision = bindingRevision
		state.healthCohort = healthCohort
		state.cacheTelemetryPendingUntil = nowMs + cacheTelemetryPendingMs
		if previousAccount > 0 and previousAccount ~= currentAccount then
			state.previousAccount = previousAccount
			state.currentAccount = currentAccount
			state.migratedAt = nowMs
			state.residenceUntil = nowMs + residenceMs
			state.cooldownUntil = nowMs + cooldownMs
			state.preferredSource = previousAccount
			state.preferredBackup = currentAccount
			state.preferredUntil = nowMs + stableBackupMs
			state.inputTokens = 0
			state.cachedTokens = 0
			state.cacheObservedAt = 0
			state.coldSamplesRemaining = coldSamplesToSkip
		else
			state.currentAccount = currentAccount
			state.previousAccount = 0
			state.preferredSource = 0
			state.preferredBackup = 0
			state.migratedAt = 0
			state.residenceUntil = 0
			state.cooldownUntil = 0
			state.preferredUntil = 0
			state.inputTokens = 0
			state.cachedTokens = 0
			state.cacheObservedAt = 0
			state.coldSamplesRemaining = 0
		end
		writeMigrationState(state)
	end

	local oldHashGeneration = nil
	if mirrorOldHash == 1 then
		oldHashGeneration = readGeneration(oldHashGenerationKey)
		if oldHashGeneration == false then
			return result(5, 0, 0, 0, 0, 0, 0)
		end
	end

	local function mirrorOldHashBinding(account, revision)
		if mirrorOldHash ~= 1 then return end
		-- These keys are a compatibility alias for the same logical session. The
		-- current-hash binding is authoritative, so replace any stale alias value
		-- (including an obsolete Redis type) in the same transaction.
		local aliasRevision = revision
		local aliasType = redis.call('TYPE', oldHashV2Key)['ok']
		local aliasAccount = nil
		local existingAliasRevision = nil
		if aliasType == 'hash' then
			local fields = redis.call('HMGET', oldHashV2Key, 'account_id', 'revision')
			aliasAccount = positiveInteger(fields[1])
			existingAliasRevision = positiveDecimal(fields[2])
		end
		local aliasGenerationFloor = maxDecimal(existingAliasRevision or '0', oldHashGeneration or '0')
		if aliasAccount == account and existingAliasRevision ~= nil then
			aliasRevision = maxDecimal(aliasRevision, aliasGenerationFloor)
		elseif aliasGenerationFloor ~= '0' then
			aliasRevision = maxDecimal(aliasRevision, incrementDecimal(aliasGenerationFloor))
		end
		redis.call('DEL', oldHashV2Key, oldHashLegacyKey)
		writeV2(oldHashV2Key, account, aliasRevision, oldHashTTLms)
		redis.call('SET', oldHashLegacyKey, account, 'PX', oldHashTTLms)
		redis.call('SET', oldHashGenerationKey, aliasRevision, 'PX', generationTTLms)
		oldHashGeneration = aliasRevision
	end

	local migrationState = nil
	if recordMigration == 1 then
		if type(healthCohort) ~= 'string' or healthCohort == '' or string.len(healthCohort) > 512 or
			cacheTelemetryPendingMs == nil or cacheTelemetryPendingMs < 0 then
			return result(4, 0, 0, 0, 0, 0, 0)
		end
		migrationState = readMigrationState()
		if migrationState == false then
			return result(4, 0, 0, 0, 0, 0, 0)
		end
	end

	local v2Type = redis.call('TYPE', v2Key)['ok']
	local currentAccount = nil
	local currentRevision = nil
	local initialized = false
	if v2Type ~= 'none' then
		if v2Type ~= 'hash' then
			return result(2, 0, 0, 0, 0, 0, 0)
		end
		local fields = redis.call('HMGET', v2Key, 'account_id', 'revision', 'updated_at_ms')
		currentAccount = positiveInteger(fields[1])
		currentRevision = positiveDecimal(fields[2])
		local updatedAtMs = positiveInteger(fields[3])
		if currentAccount == nil or currentRevision == nil or updatedAtMs == nil then
			return result(2, 0, 0, 0, 0, 0, 0)
		end
		if preserveGeneration(generationKey, currentRevision, operation ~= 'get') == false then
			return result(5, 0, 0, 0, 0, 0, 0)
		end
	else
		local legacyType = redis.call('TYPE', legacyKey)['ok']
		if legacyType ~= 'none' then
			if legacyType ~= 'string' then
				return result(3, 0, 0, 0, 0, 0, 0)
			end
			currentAccount = positiveInteger(redis.call('GET', legacyKey))
			if currentAccount == nil then
				return result(3, 0, 0, 0, 0, 0, 0)
			end
			local legacyPTTL = redis.call('PTTL', legacyKey)
			-- Lazy import must not let the monotonic generation expire before the
			-- binding whose stale CAS tokens it fences. Long-lived legacy scalars
			-- can exceed the normal one-hour generation floor, and a persistent
			-- scalar requires a persistent generation for the same reason.
			if legacyPTTL > generationTTLms then generationTTLms = legacyPTTL end
			currentRevision = nextGeneration(generationKey, 0)
			if currentRevision == false then return result(5, 0, 0, 0, 0, 0, 0) end
			if legacyPTTL == -1 then redis.call('PERSIST', generationKey) end
			writeV2(v2Key, currentAccount, currentRevision, legacyPTTL)
		elseif operation == 'initialize' then
			currentAccount = replacementAccount
			currentRevision = nextGeneration(generationKey, 0)
			if currentRevision == false then return result(5, 0, 0, 0, 0, 0, 0) end
			writeV2(v2Key, currentAccount, currentRevision, ttlMs)
			redis.call('SET', legacyKey, currentAccount, 'PX', ttlMs)
			initialized = true
		else
			return result(0, 0, 0, 0, 0, 0, 0)
		end
	end

	if operation == 'get' then
		return result(1, 0, currentAccount, currentRevision, currentAccount, currentRevision, 0)
	end
	if operation == 'initialize' then
		if initialized then
			if recordMigration == 1 then applyMigrationTransition(migrationState, 0, currentAccount, currentRevision) end
			mirrorOldHashBinding(currentAccount, currentRevision)
			return result(1, 1, 0, 0, currentAccount, currentRevision, 0)
		end
		if recordMigration == 1 then
			if currentAccount == replacementAccount then applyMigrationTransition(migrationState, 0, currentAccount, currentRevision) end
			redis.call('SET', legacyKey, currentAccount, 'PX', ttlMs)
		end
		mirrorOldHashBinding(currentAccount, currentRevision)
		return result(1, 0, currentAccount, currentRevision, currentAccount, currentRevision, 0)
	end

	if currentAccount ~= expectedAccount or currentRevision ~= expectedRevision then
		if recordMigration == 1 and operation == 'swap' and currentAccount == replacementAccount and currentRevision == incrementDecimal(expectedRevision) then
			applyMigrationTransition(migrationState, expectedAccount, currentAccount, currentRevision)
			redis.call('SET', legacyKey, currentAccount, 'PX', ttlMs)
		end
		if currentAccount == replacementAccount or (operation == 'refresh' and currentAccount == expectedAccount) then
			mirrorOldHashBinding(currentAccount, currentRevision)
		end
		return result(1, 0, currentAccount, currentRevision, currentAccount, currentRevision, 0)
	end

	-- Validate the compatibility key before changing authoritative state. Generic
	-- callers preserve a different valid scalar; an active atomic OpenAI commit
	-- repairs it from the v2 authority. Malformed data is always surfaced.
	local legacyConflict = 0
	local legacyWritable = false
	local legacyType = redis.call('TYPE', legacyKey)['ok']
	if legacyType == 'none' then
		legacyWritable = true
	elseif legacyType ~= 'string' then
		return result(3, 0, 0, 0, 0, 0, 0)
	else
		local legacyAccount = positiveInteger(redis.call('GET', legacyKey))
		if legacyAccount == nil then
			return result(3, 0, 0, 0, 0, 0, 0)
		end
		if legacyAccount == expectedAccount then
			legacyWritable = true
		else
			legacyConflict = 1
			if recordMigration == 1 then legacyWritable = true end
		end
	end

	if operation == 'refresh' then
		local updatedAtMs = redisNow()
		redis.call('HSET', v2Key, 'updated_at_ms', updatedAtMs)
		redis.call('PEXPIRE', v2Key, ttlMs)
		if legacyWritable then redis.call('SET', legacyKey, currentAccount, 'PX', ttlMs) end
		if recordMigration == 1 then applyMigrationTransition(migrationState, currentAccount, currentAccount, currentRevision) end
		mirrorOldHashBinding(currentAccount, currentRevision)
		return result(1, 1, currentAccount, currentRevision, currentAccount, currentRevision, legacyConflict)
	end

	if operation == 'swap' then
		local nextRevision = nextGeneration(generationKey, currentRevision)
		if nextRevision == false then return result(5, 0, 0, 0, 0, 0, 0) end
		writeV2(v2Key, replacementAccount, nextRevision, ttlMs)
		if legacyWritable then redis.call('SET', legacyKey, replacementAccount, 'PX', ttlMs) end
		if recordMigration == 1 then applyMigrationTransition(migrationState, currentAccount, replacementAccount, nextRevision) end
		mirrorOldHashBinding(replacementAccount, nextRevision)
		return result(1, 1, currentAccount, currentRevision, replacementAccount, nextRevision, legacyConflict)
	end

	if operation == 'delete' then
		redis.call('DEL', v2Key)
		if legacyWritable then redis.call('DEL', legacyKey) end
		return result(1, 1, currentAccount, currentRevision, 0, 0, legacyConflict)
	end

	return result(2, 0, 0, 0, 0, 0, 0)
`)

func buildSessionV2Key(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", stickySessionV2Prefix, groupID, sessionHash)
}

func buildSessionGenerationKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", stickySessionGenerationPrefix, groupID, sessionHash)
}

func validateStickySessionBindingKey(groupID int64, sessionHash string) error {
	// groupID=0 is the established cache namespace for requests without an
	// explicit group. Only negative IDs are invalid.
	if groupID < 0 || strings.TrimSpace(sessionHash) == "" {
		return service.ErrStickySessionBindingInvalid
	}
	return nil
}

func stickySessionBindingTTLMillis(ttl time.Duration) (int64, error) {
	ttlMs := ttl.Milliseconds()
	if ttlMs <= 0 {
		return 0, service.ErrStickySessionBindingInvalid
	}
	return ttlMs, nil
}

type stickySessionBindingAtomicOptions struct {
	migrationKey            string
	oldHashSessionKey       string
	coldSamplesToSkip       int
	residenceMs             int64
	cooldownMs              int64
	stableBackupMs          int64
	migrationTTLms          int64
	oldHashTTLms            int64
	healthCohort            string
	cacheTelemetryPendingMs int64
}

func optionsHealthCohort(options *stickySessionBindingAtomicOptions) string {
	if options == nil {
		return ""
	}
	return options.healthCohort
}

func optionsCacheTelemetryPendingMs(options *stickySessionBindingAtomicOptions) int64 {
	if options == nil {
		return 0
	}
	return options.cacheTelemetryPendingMs
}

func (c *gatewayCache) runSessionBindingMutation(
	ctx context.Context,
	operation string,
	groupID int64,
	sessionHash string,
	expected service.StickySessionBinding,
	replacementAccountID int64,
	ttlMs int64,
) (service.StickySessionBindingMutation, bool, error) {
	return c.runSessionBindingMutationWithOptions(ctx, operation, groupID, sessionHash, expected, replacementAccountID, ttlMs, nil)
}

func (c *gatewayCache) runSessionBindingMutationWithOptions(
	ctx context.Context,
	operation string,
	groupID int64,
	sessionHash string,
	expected service.StickySessionBinding,
	replacementAccountID int64,
	ttlMs int64,
	options *stickySessionBindingAtomicOptions,
) (service.StickySessionBindingMutation, bool, error) {
	if c == nil || c.rdb == nil {
		return service.StickySessionBindingMutation{}, false, service.ErrStickySessionBindingInvalid
	}
	v2Key := buildSessionV2Key(groupID, sessionHash)
	legacyKey := buildSessionKey(groupID, sessionHash)
	generationKey := buildSessionGenerationKey(groupID, sessionHash)
	migrationKey := v2Key
	oldHashV2Key := v2Key
	oldHashLegacyKey := legacyKey
	oldHashGenerationKey := generationKey
	recordMigration := 0
	mirrorOldHash := 0
	coldSamplesToSkip := 0
	residenceMs, cooldownMs, stableBackupMs, migrationTTLms, oldHashTTLms := int64(0), int64(0), int64(0), int64(0), int64(0)
	generationTTLms := stickySessionBindingGenerationTTL.Milliseconds()
	if ttlMs > generationTTLms {
		generationTTLms = ttlMs
	}
	if options != nil {
		recordMigration = 1
		migrationKey = options.migrationKey
		coldSamplesToSkip = options.coldSamplesToSkip
		residenceMs = options.residenceMs
		cooldownMs = options.cooldownMs
		stableBackupMs = options.stableBackupMs
		migrationTTLms = options.migrationTTLms
		if migrationTTLms > generationTTLms {
			generationTTLms = migrationTTLms
		}
		if options.oldHashSessionKey != "" {
			mirrorOldHash = 1
			oldHashV2Key = buildSessionV2Key(groupID, options.oldHashSessionKey)
			oldHashLegacyKey = buildSessionKey(groupID, options.oldHashSessionKey)
			oldHashGenerationKey = buildSessionGenerationKey(groupID, options.oldHashSessionKey)
			oldHashTTLms = options.oldHashTTLms
			if oldHashTTLms > generationTTLms {
				generationTTLms = oldHashTTLms
			}
		}
	}
	result, err := stickySessionBindingScript.Run(
		ctx,
		c.rdb,
		[]string{v2Key, legacyKey, migrationKey, oldHashV2Key, oldHashLegacyKey, generationKey, oldHashGenerationKey},
		operation,
		expected.AccountID,
		expected.Revision,
		replacementAccountID,
		ttlMs,
		recordMigration,
		coldSamplesToSkip,
		residenceMs,
		cooldownMs,
		stableBackupMs,
		migrationTTLms,
		mirrorOldHash,
		oldHashTTLms,
		generationTTLms,
		optionsHealthCohort(options),
		optionsCacheTelemetryPendingMs(options),
	).Result()
	if err != nil {
		return service.StickySessionBindingMutation{}, false, err
	}

	status, err := redisScriptInt64At(result, 0)
	if err != nil {
		return service.StickySessionBindingMutation{}, false, fmt.Errorf("parse sticky binding status: %w", err)
	}
	switch status {
	case stickyBindingScriptMissing:
		return service.StickySessionBindingMutation{}, false, nil
	case stickyBindingScriptCorruptV2:
		return service.StickySessionBindingMutation{}, false, fmt.Errorf("%w: revisioned value", service.ErrStickySessionBindingCorrupt)
	case stickyBindingScriptCorruptLegacy:
		return service.StickySessionBindingMutation{}, false, fmt.Errorf("%w: legacy scalar value", service.ErrStickySessionBindingCorrupt)
	case stickyBindingScriptCorruptState:
		return service.StickySessionBindingMutation{}, false, service.ErrOpenAIStickyMigrationCorrupt
	case stickyBindingScriptCorruptGeneration:
		return service.StickySessionBindingMutation{}, false, fmt.Errorf("%w: revision generation", service.ErrStickySessionBindingCorrupt)
	case stickyBindingScriptOK:
	default:
		return service.StickySessionBindingMutation{}, false, fmt.Errorf("unexpected sticky binding status %d", status)
	}

	values := make([]int64, 6)
	for index := 1; index <= 6; index++ {
		value, parseErr := redisScriptInt64At(result, index)
		if parseErr != nil {
			return service.StickySessionBindingMutation{}, false, fmt.Errorf("parse sticky binding value %d: %w", index, parseErr)
		}
		values[index-1] = value
	}
	mutation := service.StickySessionBindingMutation{
		Applied: values[0] == 1,
		Previous: service.StickySessionBinding{
			AccountID: values[1],
			Revision:  values[2],
		},
		Current: service.StickySessionBinding{
			AccountID: values[3],
			Revision:  values[4],
		},
		LegacyConflict: values[5] == 1,
	}
	return mutation, true, nil
}

func validStickySessionBindingAtomicDuration(value time.Duration) bool {
	return value >= 0 && value.Milliseconds() >= 0
}

func (c *gatewayCache) CommitOpenAIStickyBindingAtomic(
	ctx context.Context,
	commit service.OpenAIStickyBindingAtomicCommit,
) (service.StickySessionBindingMutation, error) {
	if validateStickySessionBindingKey(commit.GroupID, commit.SessionCacheKey) != nil || commit.TargetID <= 0 ||
		commit.ColdMigrationSamplesToSkip < 0 || !validStickySessionBindingAtomicDuration(commit.MinimumResidence) ||
		!validStickySessionBindingAtomicDuration(commit.MigrationCooldown) || !validStickySessionBindingAtomicDuration(commit.StableBackupTTL) ||
		!validStickySessionBindingAtomicDuration(commit.CacheTelemetryPending) || strings.TrimSpace(commit.HealthCohort) == "" {
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	ttlMs, err := stickySessionBindingTTLMillis(commit.BindingTTL)
	if err != nil {
		return service.StickySessionBindingMutation{}, err
	}
	migrationTTLms, err := stickySessionBindingTTLMillis(commit.MigrationStateTTL)
	if err != nil {
		return service.StickySessionBindingMutation{}, err
	}
	operation := ""
	switch commit.Kind {
	case service.OpenAIStickyBindingInitialize:
		if commit.Expected.Valid() {
			return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
		}
		operation = "initialize"
	case service.OpenAIStickyBindingRefresh:
		if !commit.Expected.Valid() || commit.Expected.AccountID != commit.TargetID {
			return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
		}
		operation = "refresh"
	case service.OpenAIStickyBindingMigrate:
		if !commit.Expected.Valid() || commit.Expected.AccountID == commit.TargetID {
			return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
		}
		operation = "swap"
	default:
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	oldHashSessionKey := strings.TrimSpace(commit.LegacySessionCacheKey)
	oldHashTTLms := int64(0)
	if oldHashSessionKey != "" {
		if oldHashSessionKey == strings.TrimSpace(commit.SessionCacheKey) || validateStickySessionBindingKey(commit.GroupID, oldHashSessionKey) != nil {
			return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
		}
		oldHashTTLms, err = stickySessionBindingTTLMillis(commit.LegacyBindingTTL)
		if err != nil {
			return service.StickySessionBindingMutation{}, err
		}
	}
	mutation, _, err := c.runSessionBindingMutationWithOptions(
		ctx,
		operation,
		commit.GroupID,
		strings.TrimSpace(commit.SessionCacheKey),
		commit.Expected,
		commit.TargetID,
		ttlMs,
		&stickySessionBindingAtomicOptions{
			migrationKey:            openAIStickyMigrationKey(commit.GroupID, strings.TrimSpace(commit.SessionCacheKey)),
			oldHashSessionKey:       oldHashSessionKey,
			coldSamplesToSkip:       commit.ColdMigrationSamplesToSkip,
			residenceMs:             commit.MinimumResidence.Milliseconds(),
			cooldownMs:              commit.MigrationCooldown.Milliseconds(),
			stableBackupMs:          commit.StableBackupTTL.Milliseconds(),
			migrationTTLms:          migrationTTLms,
			oldHashTTLms:            oldHashTTLms,
			healthCohort:            strings.TrimSpace(commit.HealthCohort),
			cacheTelemetryPendingMs: commit.CacheTelemetryPending.Milliseconds(),
		},
	)
	return mutation, err
}

func (c *gatewayCache) GetSessionBinding(ctx context.Context, groupID int64, sessionHash string) (service.StickySessionBinding, error) {
	if err := validateStickySessionBindingKey(groupID, sessionHash); err != nil {
		return service.StickySessionBinding{}, err
	}
	mutation, found, err := c.runSessionBindingMutation(ctx, "get", groupID, sessionHash, service.StickySessionBinding{}, 0, 0)
	if err != nil {
		return service.StickySessionBinding{}, err
	}
	if !found {
		return service.StickySessionBinding{}, service.ErrStickySessionNotFound
	}
	if !mutation.Current.Valid() {
		return service.StickySessionBinding{}, service.ErrStickySessionBindingCorrupt
	}
	return mutation.Current, nil
}

func (c *gatewayCache) InitializeSessionBinding(ctx context.Context, groupID int64, sessionHash string, accountID int64, ttl time.Duration) (service.StickySessionBindingMutation, error) {
	if err := validateStickySessionBindingKey(groupID, sessionHash); err != nil || accountID <= 0 {
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	ttlMs, err := stickySessionBindingTTLMillis(ttl)
	if err != nil {
		return service.StickySessionBindingMutation{}, err
	}
	mutation, _, err := c.runSessionBindingMutation(ctx, "initialize", groupID, sessionHash, service.StickySessionBinding{}, accountID, ttlMs)
	return mutation, err
}

func (c *gatewayCache) CompareAndRefreshSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected service.StickySessionBinding, ttl time.Duration) (service.StickySessionBindingMutation, error) {
	if err := validateStickySessionBindingKey(groupID, sessionHash); err != nil || !expected.Valid() {
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	ttlMs, err := stickySessionBindingTTLMillis(ttl)
	if err != nil {
		return service.StickySessionBindingMutation{}, err
	}
	mutation, _, err := c.runSessionBindingMutation(ctx, "refresh", groupID, sessionHash, expected, 0, ttlMs)
	return mutation, err
}

func (c *gatewayCache) CompareAndSwapSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected service.StickySessionBinding, newAccountID int64, ttl time.Duration) (service.StickySessionBindingMutation, error) {
	if err := validateStickySessionBindingKey(groupID, sessionHash); err != nil || !expected.Valid() || newAccountID <= 0 || newAccountID == expected.AccountID {
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	ttlMs, err := stickySessionBindingTTLMillis(ttl)
	if err != nil {
		return service.StickySessionBindingMutation{}, err
	}
	mutation, _, err := c.runSessionBindingMutation(ctx, "swap", groupID, sessionHash, expected, newAccountID, ttlMs)
	return mutation, err
}

func (c *gatewayCache) CompareAndDeleteSessionBinding(ctx context.Context, groupID int64, sessionHash string, expected service.StickySessionBinding) (service.StickySessionBindingMutation, error) {
	if err := validateStickySessionBindingKey(groupID, sessionHash); err != nil || !expected.Valid() {
		return service.StickySessionBindingMutation{}, service.ErrStickySessionBindingInvalid
	}
	mutation, _, err := c.runSessionBindingMutation(ctx, "delete", groupID, sessionHash, expected, 0, 0)
	return mutation, err
}

var _ service.StickySessionBindingCache = (*gatewayCache)(nil)
var _ service.OpenAIStickyBindingAtomicCommitStore = (*gatewayCache)(nil)
