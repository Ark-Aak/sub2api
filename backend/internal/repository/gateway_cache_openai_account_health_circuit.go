package repository

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

const openAIAccountHealthCircuitKeyPrefix = "openai_account_health_circuit:"

const (
	openAIHealthCircuitMissing = 0
	openAIHealthCircuitOK      = 1
	openAIHealthCircuitCorrupt = 2
)

var openAIAccountHealthCircuitScript = redis.NewScript(`
	redis.replicate_commands()
	local key = KEYS[1]
	local operation = ARGV[1]
	local healthRevision = ARGV[2]
	local baseCooldownMs = tonumber(ARGV[3])
	local maxCooldownMs = tonumber(ARGV[4])
	local stateTTLms = tonumber(ARGV[5])
	local token = ARGV[6]
	local probeTTLms = tonumber(ARGV[7])
	local success = tonumber(ARGV[8])

	local function nowMs()
		local now = redis.call('TIME')
		return tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000)
	end

	local function response(status, phase, openCount, revision, cooldownUntil, probeToken, probeStarted, probeExpires, changed)
		return {status, phase, openCount, revision, cooldownUntil, probeToken or '', probeStarted, probeExpires, changed}
	end

	local function positiveOrZero(raw)
		local value = tonumber(raw)
		if value == nil or value < 0 or value ~= math.floor(value) then return nil end
		return value
	end

	local function nonNegativeDecimal(raw)
		if raw == false or raw == nil then return nil end
		local value = tostring(raw)
		if string.match(value, '^%d+$') == nil then return nil end
		value = string.gsub(value, '^0+', '')
		if value == '' then value = '0' end
		return value
	end

	local function compareDecimal(left, right)
		if string.len(left) < string.len(right) then return -1 end
		if string.len(left) > string.len(right) then return 1 end
		if left < right then return -1 end
		if left > right then return 1 end
		return 0
	end

	local function readState()
		local kind = redis.call('TYPE', key)['ok']
		if kind == 'none' then return nil end
		if kind ~= 'hash' then return false end
		local values = redis.call('HMGET', key,
			'phase', 'open_count', 'tripped_revision', 'cooldown_until_ms',
			'probe_token', 'probe_started_at_ms', 'probe_expires_at_ms')
		local phase = values[1]
		local openCount = positiveOrZero(values[2])
		local revision = nonNegativeDecimal(values[3])
		local cooldownUntil = positiveOrZero(values[4])
		local probeToken = values[5] or ''
		local probeStarted = positiveOrZero(values[6])
		local probeExpires = positiveOrZero(values[7])
		if (phase ~= 'closed' and phase ~= 'open' and phase ~= 'half_open') or openCount == nil or
			revision == nil or cooldownUntil == nil or probeStarted == nil or probeExpires == nil then
			return false
		end
		if phase == 'closed' and (openCount ~= 0 or cooldownUntil ~= 0 or probeToken ~= '' or probeStarted ~= 0 or probeExpires ~= 0) then
			return false
		end
		if phase ~= 'closed' and openCount < 1 then return false end
		if phase == 'open' and probeToken ~= '' then return false end
		if phase == 'half_open' and (probeToken == '' or probeStarted < 1 or probeExpires < probeStarted) then return false end
		return {
			phase = phase,
			openCount = openCount,
			revision = revision,
			cooldownUntil = cooldownUntil,
			probeToken = probeToken,
			probeStarted = probeStarted,
			probeExpires = probeExpires
		}
	end

	local function phaseCode(phase)
		if phase == 'open' then return 1 end
		if phase == 'half_open' then return 2 end
		return 0
	end

	local function emit(state, changed)
		if state == nil then return response(0, 0, 0, 0, 0, '', 0, 0, changed or 0) end
		return response(1, phaseCode(state.phase), state.openCount, state.revision,
			state.cooldownUntil, state.probeToken, state.probeStarted, state.probeExpires, changed or 0)
	end

	local function cooldownFor(openCount)
		local duration = baseCooldownMs
		for i = 2, openCount do
			if duration >= maxCooldownMs then return maxCooldownMs end
			duration = duration * 2
		end
		if duration > maxCooldownMs then duration = maxCooldownMs end
		return duration
	end

	local function writeState(state)
		redis.call('HSET', key,
			'phase', state.phase,
			'open_count', state.openCount,
			'tripped_revision', state.revision,
			'cooldown_until_ms', state.cooldownUntil,
			'probe_token', state.probeToken,
			'probe_started_at_ms', state.probeStarted,
			'probe_expires_at_ms', state.probeExpires)
		redis.call('PEXPIRE', key, stateTTLms)
	end

	local state = readState()
	if state == false then return response(2, 0, 0, 0, 0, '', 0, 0, 0) end
	if operation == 'get' then return emit(state, 0) end
	healthRevision = nonNegativeDecimal(healthRevision)
	if healthRevision == nil then return response(2, 0, 0, 0, 0, '', 0, 0, 0) end
	local now = nowMs()

	if operation == 'trip' then
		if state ~= nil and compareDecimal(healthRevision, state.revision) <= 0 then
			return emit(state, 0)
		end
		local openCount = 1
		if state ~= nil and state.phase ~= 'closed' then openCount = state.openCount + 1 end
		state = {
			phase = 'open', openCount = openCount, revision = healthRevision,
			cooldownUntil = now + cooldownFor(openCount), probeToken = '',
			probeStarted = 0, probeExpires = 0
		}
		writeState(state)
		return emit(state, 1)
	end

	if operation == 'try_probe' then
		if state == nil then return emit(nil, 0) end
		if state.phase == 'closed' then return emit(state, 0) end
		if state.phase == 'open' and now < state.cooldownUntil then return emit(state, 0) end
		if state.phase == 'half_open' and now < state.probeExpires then return emit(state, 0) end
		state.phase = 'half_open'
		state.probeToken = token
		state.probeStarted = now
		state.probeExpires = now + probeTTLms
		writeState(state)
		return emit(state, 1)
	end

	if operation == 'renew_probe' then
		if state == nil or state.phase ~= 'half_open' or state.probeToken ~= token or now >= state.probeExpires then
			return emit(state, 0)
		end
		state.probeExpires = now + probeTTLms
		writeState(state)
		return emit(state, 1)
	end

	if operation == 'complete' then
		if state == nil or state.phase ~= 'half_open' or state.probeToken ~= token or now >= state.probeExpires then
			return emit(state, 0)
		end
		if success == 1 then
			state.phase = 'closed'
			state.openCount = 0
			state.cooldownUntil = 0
			state.probeToken = ''
			state.probeStarted = 0
			state.probeExpires = 0
			writeState(state)
			return emit(state, 1)
		end
		state.openCount = state.openCount + 1
		state.phase = 'open'
		state.cooldownUntil = now + cooldownFor(state.openCount)
		state.probeToken = ''
		state.probeStarted = 0
		state.probeExpires = 0
		writeState(state)
		return emit(state, 1)
	end

	if operation == 'cancel' then
		if state == nil or state.phase ~= 'half_open' or state.probeToken ~= token or now >= state.probeExpires then
			return emit(state, 0)
		end
		state.phase = 'open'
		state.cooldownUntil = now
		state.probeToken = ''
		state.probeStarted = 0
		state.probeExpires = 0
		writeState(state)
		return emit(state, 1)
	end

	return response(2, 0, 0, 0, 0, '', 0, 0, 0)
`)

func openAIAccountHealthCircuitKey(accountID int64, cohort string) string {
	digest := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(cohort))))
	return fmt.Sprintf("%s%d:%s", openAIAccountHealthCircuitKeyPrefix, accountID, hex.EncodeToString(digest[:]))
}

func validateOpenAIHealthCircuitInput(accountID int64, cohort string) error {
	if accountID <= 0 || strings.TrimSpace(cohort) == "" {
		return service.ErrOpenAIAccountHealthCircuitInvalid
	}
	return nil
}

func validOpenAIHealthCircuitDuration(value time.Duration) bool {
	return value >= time.Millisecond && value.Milliseconds() > 0
}

func (c *gatewayCache) runOpenAIHealthCircuit(
	ctx context.Context,
	operation string,
	accountID int64,
	cohort string,
	healthRevision int64,
	baseCooldown time.Duration,
	maxCooldown time.Duration,
	stateTTL time.Duration,
	token string,
	probeTTL time.Duration,
	success bool,
) (service.OpenAIAccountHealthCircuitState, bool, bool, error) {
	if c == nil || c.rdb == nil || validateOpenAIHealthCircuitInput(accountID, cohort) != nil {
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	if operation != "get" {
		if !validOpenAIHealthCircuitDuration(baseCooldown) || !validOpenAIHealthCircuitDuration(maxCooldown) ||
			maxCooldown < baseCooldown || !validOpenAIHealthCircuitDuration(stateTTL) {
			return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitInvalid
		}
	}
	if (operation == "try_probe" || operation == "renew_probe" || operation == "complete" || operation == "cancel") && strings.TrimSpace(token) == "" {
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	if (operation == "try_probe" || operation == "renew_probe") && !validOpenAIHealthCircuitDuration(probeTTL) {
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitInvalid
	}

	successInt := 0
	if success {
		successInt = 1
	}
	result, err := openAIAccountHealthCircuitScript.Run(ctx, c.rdb, []string{openAIAccountHealthCircuitKey(accountID, cohort)},
		operation, healthRevision, baseCooldown.Milliseconds(), maxCooldown.Milliseconds(), stateTTL.Milliseconds(), token, probeTTL.Milliseconds(), successInt).Result()
	if err != nil {
		return service.OpenAIAccountHealthCircuitState{}, false, false, err
	}
	status, err := redisScriptInt64At(result, 0)
	if err != nil {
		return service.OpenAIAccountHealthCircuitState{}, false, false, fmt.Errorf("parse openai health circuit status: %w", err)
	}
	if status == openAIHealthCircuitCorrupt {
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitCorrupt
	}
	if status == openAIHealthCircuitMissing {
		changed, parseErr := redisScriptInt64At(result, 8)
		if parseErr != nil {
			return service.OpenAIAccountHealthCircuitState{}, false, false, parseErr
		}
		return service.OpenAIAccountHealthCircuitState{}, false, changed == 1, nil
	}
	if status != openAIHealthCircuitOK {
		return service.OpenAIAccountHealthCircuitState{}, false, false, fmt.Errorf("unexpected openai health circuit status %d", status)
	}

	values := make([]int64, 7)
	for i, resultIndex := range []int{1, 2, 3, 4, 6, 7, 8} {
		values[i], err = redisScriptInt64At(result, resultIndex)
		if err != nil {
			return service.OpenAIAccountHealthCircuitState{}, false, false, fmt.Errorf("parse openai health circuit value %d: %w", resultIndex, err)
		}
	}
	probeToken := ""
	if raw, ok := result.([]interface{}); ok && len(raw) > 5 {
		switch value := raw[5].(type) {
		case string:
			probeToken = value
		case []byte:
			probeToken = string(value)
		}
	}
	phase := service.OpenAIAccountHealthCircuitClosed
	switch values[0] {
	case 0:
		phase = service.OpenAIAccountHealthCircuitClosed
	case 1:
		phase = service.OpenAIAccountHealthCircuitOpen
	case 2:
		phase = service.OpenAIAccountHealthCircuitHalfOpen
	default:
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitCorrupt
	}
	state := service.OpenAIAccountHealthCircuitState{
		AccountID: accountID, Cohort: strings.ToLower(strings.TrimSpace(cohort)), Phase: phase,
		OpenCount: int(values[1]), TrippedRevision: values[2], CooldownUntilUnixMilli: values[3],
		ProbeToken: probeToken, ProbeStartedAtUnixMilli: values[4], ProbeExpiresAtUnixMilli: values[5],
	}
	if !state.Valid() {
		return service.OpenAIAccountHealthCircuitState{}, false, false, service.ErrOpenAIAccountHealthCircuitCorrupt
	}
	return state, true, values[6] == 1, nil
}

func (c *gatewayCache) GetOpenAIAccountHealthCircuit(ctx context.Context, accountID int64, cohort string) (service.OpenAIAccountHealthCircuitState, error) {
	state, found, _, err := c.runOpenAIHealthCircuit(ctx, "get", accountID, cohort, 0, 0, 0, 0, "", 0, false)
	if err != nil {
		return service.OpenAIAccountHealthCircuitState{}, err
	}
	if !found {
		return service.OpenAIAccountHealthCircuitState{AccountID: accountID, Cohort: strings.ToLower(strings.TrimSpace(cohort)), Phase: service.OpenAIAccountHealthCircuitClosed}, nil
	}
	return state, nil
}

func (c *gatewayCache) TripOpenAIAccountHealthCircuit(ctx context.Context, accountID int64, cohort string, healthRevision int64, baseCooldown, maxCooldown, ttl time.Duration) (service.OpenAIAccountHealthCircuitState, error) {
	if healthRevision <= 0 {
		return service.OpenAIAccountHealthCircuitState{}, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	state, _, _, err := c.runOpenAIHealthCircuit(ctx, "trip", accountID, cohort, healthRevision, baseCooldown, maxCooldown, ttl, "", 0, false)
	return state, err
}

func (c *gatewayCache) TryAcquireOpenAIAccountHealthProbe(ctx context.Context, accountID int64, cohort, token string, probeTTL, stateTTL time.Duration) (service.OpenAIAccountHealthCircuitState, bool, error) {
	state, found, changed, err := c.runOpenAIHealthCircuit(ctx, "try_probe", accountID, cohort, 0, time.Millisecond, time.Millisecond, stateTTL, token, probeTTL, false)
	if err != nil || !found {
		return state, false, err
	}
	return state, changed && state.Phase == service.OpenAIAccountHealthCircuitHalfOpen && state.ProbeToken == token, nil
}

func (c *gatewayCache) RenewOpenAIAccountHealthProbe(ctx context.Context, probe service.OpenAIAccountHealthProbe, probeTTL, stateTTL time.Duration) (bool, error) {
	if !probe.Valid() {
		return false, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	state, _, changed, err := c.runOpenAIHealthCircuit(ctx, "renew_probe", probe.AccountID, probe.Cohort, 0, time.Millisecond, time.Millisecond, stateTTL, probe.Token, probeTTL, false)
	if err != nil {
		return false, err
	}
	return changed && state.Phase == service.OpenAIAccountHealthCircuitHalfOpen && state.ProbeToken == probe.Token, nil
}

func (c *gatewayCache) CompleteOpenAIAccountHealthProbe(ctx context.Context, probe service.OpenAIAccountHealthProbe, success bool, baseCooldown, maxCooldown, stateTTL time.Duration) (service.OpenAIAccountHealthCircuitState, bool, error) {
	if !probe.Valid() {
		return service.OpenAIAccountHealthCircuitState{}, false, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	state, _, changed, err := c.runOpenAIHealthCircuit(ctx, "complete", probe.AccountID, probe.Cohort, 0, baseCooldown, maxCooldown, stateTTL, probe.Token, 0, success)
	return state, changed, err
}

func (c *gatewayCache) CancelOpenAIAccountHealthProbe(ctx context.Context, probe service.OpenAIAccountHealthProbe, stateTTL time.Duration) (bool, error) {
	if !probe.Valid() {
		return false, service.ErrOpenAIAccountHealthCircuitInvalid
	}
	_, _, changed, err := c.runOpenAIHealthCircuit(ctx, "cancel", probe.AccountID, probe.Cohort, 0, time.Millisecond, time.Millisecond, stateTTL, probe.Token, 0, false)
	return changed, err
}

var _ service.OpenAIAccountHealthProbeRenewalStore = (*gatewayCache)(nil)
