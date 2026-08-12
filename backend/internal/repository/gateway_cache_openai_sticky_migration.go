package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const openAIStickyMigrationKeyPrefix = "openai_sticky_migration:"

const (
	openAIStickyMigrationMissing = 0
	openAIStickyMigrationOK      = 1
	openAIStickyMigrationCorrupt = 2
)

var openAIStickyMigrationScript = redis.NewScript(`
	redis.replicate_commands()
	local key = KEYS[1]
	local bindingKey = KEYS[2]
	local operation = ARGV[1]
	local previousAccount = tonumber(ARGV[2])
	local currentAccount = tonumber(ARGV[3])
	local residenceMs = tonumber(ARGV[4])
	local cooldownMs = tonumber(ARGV[5])
	local stableBackupMs = tonumber(ARGV[6])
	local stateTTLms = tonumber(ARGV[7])
	local inputTokens = tonumber(ARGV[8])
	local cachedTokens = tonumber(ARGV[9])
	local bindingRevision = ARGV[10]
	local coldSamplesToSkip = tonumber(ARGV[11])
	local expectedSourceBindingRevision = ARGV[12]
	local healthCohort = ARGV[13]
	local cacheTelemetryPendingMs = tonumber(ARGV[14])

	local function nowMs()
		local now = redis.call('TIME')
		return tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
	end

	local function integer(raw, minimum)
		local value = tonumber(raw)
		if value == nil or value < minimum or value ~= math.floor(value) then return nil end
		return value
	end

	local function optionalInteger(raw, minimum)
		if raw == false or raw == nil then return 0 end
		return integer(raw, minimum)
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

	local function response(status, state, changed)
		if state == nil then return {status, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, '', 0, changed or 0} end
		return {status, state.revision, state.bindingRevision, state.currentAccount,
			state.previousAccount, state.preferredSource, state.preferredBackup,
			state.migratedAt, state.residenceUntil, state.cooldownUntil,
			state.preferredUntil, state.inputTokens, state.cachedTokens,
			state.cacheObservedAt, state.coldSamplesRemaining, state.healthCohort,
			state.cacheTelemetryPendingUntil, changed or 0}
	end

	local function emptyState(account)
		return {
			revision = 1, bindingRevision = '0', currentAccount = account, previousAccount = 0,
			preferredSource = 0, preferredBackup = 0, migratedAt = 0,
			residenceUntil = 0, cooldownUntil = 0, preferredUntil = 0,
			inputTokens = 0, cachedTokens = 0, cacheObservedAt = 0,
			healthCohort = '', cacheTelemetryPendingUntil = 0,
			coldSamplesRemaining = 0
		}
	end

	local function readState()
		local kind = redis.call('TYPE', key)['ok']
		if kind == 'none' then return nil end
		if kind ~= 'hash' then return false end
		local values = redis.call('HMGET', key,
			'revision', 'current_account_id', 'previous_account_id',
			'preferred_source_account_id', 'preferred_backup_account_id',
			'migrated_at_ms', 'residence_until_ms', 'migration_cooldown_until_ms',
			'preferred_backup_until_ms', 'last_input_tokens', 'last_cached_tokens',
			'cache_observed_at_ms', 'binding_revision', 'cold_migration_samples_remaining',
			'health_cohort', 'cache_telemetry_pending_until_ms')
		local storedBindingRevision = nonNegativeDecimal(values[13] or '0')
		if storedBindingRevision == nil then return false end
		local state = {
			revision = integer(values[1], 1), currentAccount = integer(values[2], 1),
			previousAccount = integer(values[3], 0), preferredSource = integer(values[4], 0),
			preferredBackup = integer(values[5], 0), migratedAt = integer(values[6], 0),
			residenceUntil = integer(values[7], 0), cooldownUntil = integer(values[8], 0),
			preferredUntil = integer(values[9], 0), inputTokens = integer(values[10], 0),
			cachedTokens = integer(values[11], 0), cacheObservedAt = integer(values[12], 0),
			bindingRevision = storedBindingRevision,
			coldSamplesRemaining = optionalInteger(values[14], 0),
			healthCohort = values[15] or '',
			cacheTelemetryPendingUntil = optionalInteger(values[16], 0)
		}
		for key, value in pairs(state) do
			if value == nil or (key == 'healthCohort' and type(value) ~= 'string') then return false end
		end
		return state
	end

	local function readBinding()
		local kind = redis.call('TYPE', bindingKey)['ok']
		if kind == 'none' then return nil end
		if kind ~= 'hash' then return false end
		local values = redis.call('HMGET', bindingKey, 'account_id', 'revision')
		local binding = {account = integer(values[1], 1), revision = positiveDecimal(values[2])}
		if binding.account == nil or binding.revision == nil then return false end
		return binding
	end

	local function writeState(state)
		redis.call('HSET', key,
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
		redis.call('PEXPIRE', key, stateTTLms)
	end

	local state = readState()
	if state == false then return response(2, nil, 0) end
	if operation == 'get' then
		if state == nil then return response(0, nil, 0) end
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or state.bindingRevision == '0' or
			state.currentAccount ~= binding.account or state.bindingRevision ~= binding.revision then
			-- Migration memory may outlive the sticky binding TTL. Delete it instead
			-- of letting a later same-account initialization resurrect an old
			-- residence/cooldown generation.
			redis.call('DEL', key)
			return response(0, nil, 0)
		end
		return response(1, state, 0)
	end
	bindingRevision = nonNegativeDecimal(bindingRevision)
	if bindingRevision == nil then return response(2, nil, 0) end
	expectedSourceBindingRevision = nonNegativeDecimal(expectedSourceBindingRevision)
	if expectedSourceBindingRevision == nil then return response(2, nil, 0) end
	if healthCohort == nil then healthCohort = '' end
	if type(healthCohort) ~= 'string' or string.len(healthCohort) > 512 or
		cacheTelemetryPendingMs == nil or cacheTelemetryPendingMs < 0 then
		return response(2, nil, 0)
	end
	local now = nowMs()

	if operation == 'transition' then
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or binding.account ~= currentAccount or binding.revision ~= bindingRevision then
			if state == nil then return response(0, nil, 0) end
			return response(1, state, 0)
		end
		if state ~= nil and state.currentAccount == currentAccount and state.bindingRevision == bindingRevision then
			state.revision = state.revision + 1
			state.healthCohort = healthCohort
			state.cacheTelemetryPendingUntil = now + cacheTelemetryPendingMs
			writeState(state)
			return response(1, state, 1)
		end
		-- Migration hashes written before binding_revision was introduced can be
		-- upgraded by an authoritative refresh without losing residence/cooldown.
		if state ~= nil and state.currentAccount == currentAccount and
			state.bindingRevision == '0' and previousAccount == currentAccount then
			state.revision = state.revision + 1
			state.bindingRevision = bindingRevision
			state.healthCohort = healthCohort
			state.cacheTelemetryPendingUntil = now + cacheTelemetryPendingMs
			writeState(state)
			return response(1, state, 1)
		end
		if state == nil then
			state = emptyState(currentAccount)
		else
			state.revision = state.revision + 1
		end
		state.bindingRevision = bindingRevision
		state.healthCohort = healthCohort
		state.cacheTelemetryPendingUntil = now + cacheTelemetryPendingMs
		if previousAccount > 0 and previousAccount ~= currentAccount then
			state.previousAccount = previousAccount
			state.currentAccount = currentAccount
			state.migratedAt = now
			state.residenceUntil = now + residenceMs
			state.cooldownUntil = now + cooldownMs
			state.preferredSource = previousAccount
			state.preferredBackup = currentAccount
			state.preferredUntil = now + stableBackupMs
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
		writeState(state)
		return response(1, state, 1)
	end

	if operation == 'consume_cold' then
		if state == nil then return response(0, nil, 0) end
		if state.coldSamplesRemaining <= 0 or state.previousAccount <= 0 or
			state.currentAccount ~= currentAccount or state.bindingRevision ~= bindingRevision or
			state.healthCohort ~= healthCohort then
			return response(1, state, 0)
		end
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or binding.account ~= currentAccount or binding.revision ~= bindingRevision then
			return response(1, state, 0)
		end
		state.revision = state.revision + 1
		state.coldSamplesRemaining = state.coldSamplesRemaining - 1
		writeState(state)
		return response(1, state, 1)
	end

	if operation == 'usage' then
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or binding.account ~= currentAccount or binding.revision ~= bindingRevision then
			if state == nil then return response(0, nil, 0) end
			return response(1, state, 0)
		end
		if state == nil or state.currentAccount ~= currentAccount or state.bindingRevision ~= binding.revision or
			state.healthCohort ~= healthCohort then return response(1, state, 0) end
		state.revision = state.revision + 1
		state.inputTokens = inputTokens
		state.cachedTokens = cachedTokens
		state.cacheObservedAt = now
		state.cacheTelemetryPendingUntil = 0
		writeState(state)
		return response(1, state, 1)
	end

	if operation == 'claim' then
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or binding.account ~= previousAccount or
			(expectedSourceBindingRevision ~= '0' and binding.revision ~= expectedSourceBindingRevision) then
			return response(0, nil, 0)
		end
		if state ~= nil and state.bindingRevision == binding.revision and
			state.preferredSource == previousAccount and
			state.preferredBackup > 0 and now < state.preferredUntil then
			redis.call('PEXPIRE', key, stateTTLms)
			return response(1, state, 0)
		end
		if state == nil or state.currentAccount ~= previousAccount or state.bindingRevision ~= binding.revision then
			state = emptyState(previousAccount)
		else
			state.revision = state.revision + 1
		end
		state.bindingRevision = binding.revision
		state.preferredSource = previousAccount
		state.preferredBackup = currentAccount
		state.preferredUntil = now + stableBackupMs
		writeState(state)
		return response(1, state, 1)
	end

	if operation == 'replace_claim' then
		local binding = readBinding()
		if binding == false then return response(2, nil, 0) end
		if binding == nil or binding.account ~= previousAccount or
			(expectedSourceBindingRevision ~= '0' and binding.revision ~= expectedSourceBindingRevision) then
			return response(0, nil, 0)
		end
		local expectedBackup = inputTokens
		local expectedRevision = tonumber(bindingRevision)
		if state == nil or state.bindingRevision ~= binding.revision or
			state.preferredSource ~= previousAccount or state.preferredBackup <= 0 or
			now >= state.preferredUntil then
			return response(0, nil, 0)
		end
		if state.preferredBackup ~= expectedBackup or state.revision ~= expectedRevision then
			redis.call('PEXPIRE', key, stateTTLms)
			return response(1, state, 0)
		end
		state.revision = state.revision + 1
		state.preferredBackup = currentAccount
		state.preferredUntil = now + stableBackupMs
		writeState(state)
		return response(1, state, 1)
	end

	return response(2, nil, 0)
`)

func openAIStickyMigrationKey(groupID int64, sessionHash string) string {
	return fmt.Sprintf("%s%d:%s", openAIStickyMigrationKeyPrefix, groupID, strings.TrimSpace(sessionHash))
}

func validateOpenAIStickyMigrationKey(groupID int64, sessionHash string) error {
	if groupID < 0 || strings.TrimSpace(sessionHash) == "" {
		return service.ErrOpenAIStickyMigrationInvalid
	}
	return nil
}

func (c *gatewayCache) runOpenAIStickyMigration(
	ctx context.Context,
	operation string,
	groupID int64,
	sessionHash string,
	previousAccountID int64,
	currentAccountID int64,
	residence time.Duration,
	cooldown time.Duration,
	stableBackupTTL time.Duration,
	stateTTL time.Duration,
	inputTokens int64,
	cachedTokens int64,
	bindingRevision int64,
	coldMigrationSamplesToSkip int,
	expectedSourceBindingRevision int64,
	healthCohort string,
	cacheTelemetryPending time.Duration,
) (service.OpenAIStickyMigrationState, bool, bool, error) {
	if c == nil || c.rdb == nil || validateOpenAIStickyMigrationKey(groupID, sessionHash) != nil {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if operation != "get" && (currentAccountID <= 0 || previousAccountID < 0 || inputTokens < 0 || cachedTokens < 0 || cachedTokens > inputTokens ||
		residence < 0 || cooldown < 0 || stableBackupTTL < 0 || stateTTL < time.Millisecond || cacheTelemetryPending < 0) {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if (operation == "claim" || operation == "replace_claim") && previousAccountID <= 0 {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if (operation == "transition" || operation == "consume_cold" || operation == "usage" || operation == "replace_claim") && bindingRevision <= 0 {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if operation == "replace_claim" && inputTokens <= 0 {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if coldMigrationSamplesToSkip < 0 || expectedSourceBindingRevision < 0 {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	if (operation == "transition" || operation == "consume_cold" || operation == "usage") && strings.TrimSpace(healthCohort) == "" {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationInvalid
	}
	result, err := openAIStickyMigrationScript.Run(ctx, c.rdb, []string{
		openAIStickyMigrationKey(groupID, sessionHash),
		buildSessionV2Key(groupID, sessionHash),
	},
		operation, previousAccountID, currentAccountID, residence.Milliseconds(), cooldown.Milliseconds(),
		stableBackupTTL.Milliseconds(), stateTTL.Milliseconds(), inputTokens, cachedTokens,
		bindingRevision, coldMigrationSamplesToSkip, expectedSourceBindingRevision,
		strings.TrimSpace(healthCohort), cacheTelemetryPending.Milliseconds()).Result()
	if err != nil {
		return service.OpenAIStickyMigrationState{}, false, false, err
	}
	status, err := redisScriptInt64At(result, 0)
	if err != nil {
		return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("parse openai sticky migration status: %w", err)
	}
	if status == openAIStickyMigrationCorrupt {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationCorrupt
	}
	if status == openAIStickyMigrationMissing {
		return service.OpenAIStickyMigrationState{}, false, false, nil
	}
	if status != openAIStickyMigrationOK {
		return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("unexpected openai sticky migration status %d", status)
	}
	values := make([]int64, 16)
	for i := 0; i < 14; i++ {
		values[i], err = redisScriptInt64At(result, i+1)
		if err != nil {
			return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("parse openai sticky migration value %d: %w", i+1, err)
		}
	}
	healthCohortValue, err := redisScriptStringAt(result, 15)
	if err != nil {
		return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("parse openai sticky migration health cohort: %w", err)
	}
	values[14], err = redisScriptInt64At(result, 16)
	if err != nil {
		return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("parse openai sticky migration pending deadline: %w", err)
	}
	values[15], err = redisScriptInt64At(result, 17)
	if err != nil {
		return service.OpenAIStickyMigrationState{}, false, false, fmt.Errorf("parse openai sticky migration changed flag: %w", err)
	}
	state := service.OpenAIStickyMigrationState{
		Revision: values[0], BindingRevision: values[1], CurrentAccountID: values[2], PreviousAccountID: values[3],
		PreferredSourceAccountID: values[4], PreferredBackupAccountID: values[5],
		MigratedAtUnixMilli: values[6], ResidenceUntilUnixMilli: values[7],
		MigrationCooldownUntilMilli: values[8], PreferredBackupUntilMilli: values[9],
		LastInputTokens: values[10], LastCachedTokens: values[11], CacheObservedAtUnixMilli: values[12],
		ColdMigrationSamplesRemaining: values[13], HealthCohort: healthCohortValue,
		CacheTelemetryPendingUntilMS: values[14],
	}
	if !state.Valid() {
		return service.OpenAIStickyMigrationState{}, false, false, service.ErrOpenAIStickyMigrationCorrupt
	}
	return state, true, values[15] == 1, nil
}

func (c *gatewayCache) GetOpenAIStickyMigrationState(ctx context.Context, groupID int64, sessionHash string) (service.OpenAIStickyMigrationState, error) {
	state, found, _, err := c.runOpenAIStickyMigration(ctx, "get", groupID, sessionHash, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, "", 0)
	if err != nil {
		return service.OpenAIStickyMigrationState{}, err
	}
	if !found {
		return service.OpenAIStickyMigrationState{}, service.ErrOpenAIStickyMigrationNotFound
	}
	return state, nil
}

func (c *gatewayCache) RecordOpenAIStickyBindingTransition(ctx context.Context, groupID int64, sessionHash string, previousAccountID, currentAccountID, bindingRevision int64, healthCohort string, coldMigrationSamplesToSkip int, cacheTelemetryPending, residence, cooldown, stableBackupTTL, stateTTL time.Duration) (service.OpenAIStickyMigrationState, error) {
	state, _, _, err := c.runOpenAIStickyMigration(ctx, "transition", groupID, sessionHash, previousAccountID, currentAccountID, residence, cooldown, stableBackupTTL, stateTTL, 0, 0, bindingRevision, coldMigrationSamplesToSkip, 0, healthCohort, cacheTelemetryPending)
	return state, err
}

func (c *gatewayCache) ConsumeOpenAIStickyColdMigrationSample(ctx context.Context, groupID int64, sessionHash string, currentAccountID, bindingRevision int64, healthCohort string, stateTTL time.Duration) (bool, error) {
	_, _, consumed, err := c.runOpenAIStickyMigration(ctx, "consume_cold", groupID, sessionHash, 0, currentAccountID, 0, 0, 0, stateTTL, 0, 0, bindingRevision, 0, 0, healthCohort, 0)
	return consumed, err
}

func (c *gatewayCache) RecordOpenAIStickyCacheUsage(ctx context.Context, groupID int64, sessionHash string, currentAccountID, bindingRevision int64, healthCohort string, inputTokens, cachedTokens int64, stateTTL time.Duration) (service.OpenAIStickyMigrationState, error) {
	state, _, _, err := c.runOpenAIStickyMigration(ctx, "usage", groupID, sessionHash, 0, currentAccountID, 0, 0, 0, stateTTL, inputTokens, cachedTokens, bindingRevision, 0, 0, healthCohort, 0)
	return state, err
}

func (c *gatewayCache) ClaimOpenAIStickyPreferredBackup(ctx context.Context, groupID int64, sessionHash string, sourceAccountID, proposedBackupAccountID int64, stableBackupTTL, stateTTL time.Duration) (int64, error) {
	claim, err := c.ClaimOpenAIStickyPreferredBackupState(ctx, groupID, sessionHash, sourceAccountID, 0, proposedBackupAccountID, stableBackupTTL, stateTTL)
	return claim.WinnerID, err
}

func (c *gatewayCache) ClaimOpenAIStickyPreferredBackupState(ctx context.Context, groupID int64, sessionHash string, sourceAccountID, expectedSourceBindingRevision, proposedBackupAccountID int64, stableBackupTTL, stateTTL time.Duration) (service.OpenAIStickyPreferredBackupClaim, error) {
	state, found, _, err := c.runOpenAIStickyMigration(ctx, "claim", groupID, sessionHash, sourceAccountID, proposedBackupAccountID, 0, 0, stableBackupTTL, stateTTL, 0, 0, 0, 0, expectedSourceBindingRevision, "", 0)
	if err != nil {
		return service.OpenAIStickyPreferredBackupClaim{}, err
	}
	if !found {
		return service.OpenAIStickyPreferredBackupClaim{}, service.ErrOpenAIStickyMigrationSourceChanged
	}
	if state.PreferredSourceAccountID != sourceAccountID || state.PreferredBackupAccountID <= 0 {
		return service.OpenAIStickyPreferredBackupClaim{}, service.ErrOpenAIStickyMigrationCorrupt
	}
	return service.OpenAIStickyPreferredBackupClaim{
		WinnerID:      state.PreferredBackupAccountID,
		StateRevision: state.Revision,
	}, nil
}

func (c *gatewayCache) ReplaceOpenAIStickyPreferredBackup(
	ctx context.Context,
	groupID int64,
	sessionHash string,
	sourceAccountID int64,
	expectedSourceBindingRevision int64,
	expectedBackupAccountID int64,
	expectedStateRevision int64,
	proposedBackupAccountID int64,
	stableBackupTTL time.Duration,
	stateTTL time.Duration,
) (service.OpenAIStickyPreferredBackupClaim, bool, error) {
	state, found, replaced, err := c.runOpenAIStickyMigration(
		ctx,
		"replace_claim",
		groupID,
		sessionHash,
		sourceAccountID,
		proposedBackupAccountID,
		0,
		0,
		stableBackupTTL,
		stateTTL,
		expectedBackupAccountID,
		0,
		expectedStateRevision,
		0,
		expectedSourceBindingRevision,
		"",
		0,
	)
	if err != nil {
		return service.OpenAIStickyPreferredBackupClaim{}, false, err
	}
	if !found {
		return service.OpenAIStickyPreferredBackupClaim{}, false, service.ErrOpenAIStickyMigrationSourceChanged
	}
	if state.PreferredSourceAccountID != sourceAccountID || state.PreferredBackupAccountID <= 0 {
		return service.OpenAIStickyPreferredBackupClaim{}, false, service.ErrOpenAIStickyMigrationCorrupt
	}
	return service.OpenAIStickyPreferredBackupClaim{
		WinnerID:      state.PreferredBackupAccountID,
		StateRevision: state.Revision,
	}, replaced, nil
}

var _ service.OpenAIStickyMigrationClaimStore = (*gatewayCache)(nil)
