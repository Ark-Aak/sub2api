<template>
  <section
    class="border-t border-gray-100 pt-5 dark:border-dark-700"
    data-testid="openai-admission-policy-settings"
  >
    <div class="flex flex-col gap-4 lg:flex-row lg:items-start lg:justify-between">
      <div class="min-w-0">
        <h3 class="text-sm font-semibold text-gray-900 dark:text-white">
          {{ t("admin.settings.openaiAdmissionPolicy.title") }}
        </h3>
        <p class="mt-1 max-w-3xl text-xs text-gray-500 dark:text-gray-400">
          {{ t("admin.settings.openaiAdmissionPolicy.description") }}
        </p>
      </div>

      <div
        class="inline-flex w-full shrink-0 rounded-md border border-gray-200 bg-gray-50 p-1 sm:w-auto dark:border-dark-600 dark:bg-dark-800"
        role="radiogroup"
        :aria-label="t('admin.settings.openaiAdmissionPolicy.modeLabel')"
      >
        <button
          v-for="option in modeOptions"
          :key="option.value"
          type="button"
          role="radio"
          :aria-checked="policy.mode === option.value"
          :class="[
            'min-w-0 flex-1 px-3 py-1.5 text-xs font-medium transition-colors sm:flex-none',
            policy.mode === option.value
              ? 'rounded bg-white text-primary-700 shadow-sm dark:bg-dark-700 dark:text-primary-300'
              : 'text-gray-500 hover:text-gray-800 dark:text-gray-400 dark:hover:text-gray-200',
          ]"
          :data-testid="`openai-admission-mode-${option.value}`"
          @click="policy.mode = option.value"
        >
          {{ option.label }}
        </button>
      </div>
    </div>

    <div
      :class="[
        'mt-4 border-l-2 px-3 py-2 text-xs',
        policy.mode === 'off'
          ? 'border-gray-300 bg-gray-50 text-gray-700 dark:border-gray-600 dark:bg-dark-800 dark:text-gray-300'
          : policy.mode === 'shadow'
            ? 'border-primary-400 bg-primary-50/60 text-primary-800 dark:bg-primary-950/20 dark:text-primary-200'
            : 'border-emerald-400 bg-emerald-50/60 text-emerald-800 dark:bg-emerald-950/20 dark:text-emerald-200',
      ]"
    >
      {{ modeNotice }}
    </div>

    <div
      v-if="policy.mode !== 'off' && policy.rollout.percentage === 0"
      class="mt-2 border-l-2 border-amber-400 bg-amber-50 px-3 py-2 text-xs font-medium text-amber-800 dark:bg-amber-950/20 dark:text-amber-200"
      data-testid="openai-admission-zero-rollout-warning"
    >
      {{ t("admin.settings.openaiAdmissionPolicy.zeroRolloutNotice") }}
    </div>

    <div class="mt-5 grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
      <label class="block">
        <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.rolloutPercentage") }}</span>
        <div class="relative mt-1">
          <input
            v-model.number="policy.rollout.percentage"
            class="input pr-9"
            type="number"
            min="0"
            max="100"
            step="1"
          />
          <span class="field-suffix">%</span>
        </div>
      </label>

      <label class="block md:col-span-1 xl:col-span-2">
        <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.groupAllowlist") }}</span>
        <input
          v-model="groupAllowlistDraft"
          :class="[
            'input mt-1',
            groupAllowlistError
              ? 'border-red-400 focus:border-red-500 focus:ring-red-500/20'
              : '',
          ]"
          type="text"
          inputmode="numeric"
          :aria-invalid="Boolean(groupAllowlistError)"
          :placeholder="t('admin.settings.openaiAdmissionPolicy.groupAllowlistPlaceholder')"
          @input="validateGroupAllowlistDraft"
          @blur="commitGroupAllowlist"
          @keydown.enter.prevent="commitGroupAllowlist"
        />
        <span
          v-if="groupAllowlistError"
          class="mt-1 block text-xs text-red-600 dark:text-red-400"
        >
          {{ groupAllowlistError }}
        </span>
      </label>
    </div>

    <div class="mt-5 divide-y divide-gray-100 border-y border-gray-100 dark:divide-dark-700 dark:border-dark-700">
      <details class="policy-disclosure group" open>
        <summary class="policy-summary">
          <span>
            <span class="policy-summary-title">{{ t("admin.settings.openaiAdmissionPolicy.admissionTitle") }}</span>
            <span class="policy-summary-description">{{ t("admin.settings.openaiAdmissionPolicy.admissionDescription") }}</span>
          </span>
          <Icon name="chevronDown" size="sm" class="policy-chevron group-open:rotate-180" />
        </summary>
        <div class="policy-grid">
          <label class="block">
            <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.waitStrategy") }}</span>
            <Select
              v-model="policy.admission.wait_strategy"
              class="mt-1"
              :options="waitStrategyOptions"
              :searchable="false"
            />
          </label>
          <NumberField
            v-model="policy.admission.max_reselect_attempts"
            :label="t('admin.settings.openaiAdmissionPolicy.maxReselectAttempts')"
            :min="0"
            :max="8"
            :step="1"
          />
          <NumberField
            v-model="policy.admission.total_wait_timeout_ms"
            :label="t('admin.settings.openaiAdmissionPolicy.totalWaitTimeout')"
            :min="1000"
            :max="300000"
            :step="1000"
            suffix="ms"
          />
          <NumberField
            v-model="policy.admission.wait_slice_ms"
            :label="t('admin.settings.openaiAdmissionPolicy.waitSlice')"
            :min="100"
            :max="30000"
            :step="100"
            suffix="ms"
          />
          <NumberField
            v-model="policy.lease.renew_interval_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.renewInterval')"
            :min="5"
            :max="600"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.lease.operation_timeout_ms"
            :label="t('admin.settings.openaiAdmissionPolicy.leaseOperationTimeout')"
            :min="50"
            :max="5000"
            :step="50"
            suffix="ms"
          />
          <NumberField
            v-model="policy.lease.fail_closed_after_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.failClosedAfter')"
            :min="5"
            :max="1800"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.lease.upstream_drain_timeout_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.upstreamDrainTimeout')"
            :min="1"
            :max="600"
            :step="1"
            suffix="s"
          />
          <div class="md:col-span-2 xl:col-span-3">
            <div class="flex flex-wrap gap-2">
              <span class="locked-policy">{{ t("admin.settings.openaiAdmissionPolicy.freshRecheckLocked") }}</span>
              <span class="locked-policy">{{ t("admin.settings.openaiAdmissionPolicy.reserveBeforeForwardLocked") }}</span>
              <span class="locked-policy">{{ t("admin.settings.openaiAdmissionPolicy.drainLocked") }}</span>
            </div>
          </div>
        </div>
      </details>

      <details class="policy-disclosure group">
        <summary class="policy-summary">
          <span>
            <span class="policy-summary-title">{{ t("admin.settings.openaiAdmissionPolicy.healthTitle") }}</span>
            <span class="policy-summary-description">{{ t("admin.settings.openaiAdmissionPolicy.healthDescription") }}</span>
          </span>
          <Icon name="chevronDown" size="sm" class="policy-chevron group-open:rotate-180" />
        </summary>
        <div class="policy-grid">
          <NumberField
            v-model="policy.sticky.min_samples"
            :label="t('admin.settings.openaiAdmissionPolicy.minSamples')"
            :min="1"
            :max="100"
            :step="1"
          />
          <NumberField
            v-model="policy.sticky.sample_window"
            :label="t('admin.settings.openaiAdmissionPolicy.sampleWindow')"
            :min="8"
            :max="64"
            :step="1"
          />
          <NumberField
            v-model="policy.sticky.sample_max_age_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.sampleMaxAge')"
            :min="30"
            :max="86400"
            :step="30"
            suffix="s"
          />
          <NumberField
            v-model="policy.sticky.absolute_ttft_ms"
            :label="t('admin.settings.openaiAdmissionPolicy.absoluteTTFT')"
            :min="100"
            :max="120000"
            :step="100"
            suffix="ms"
          />
          <NumberField
            v-model="policy.sticky.relative_ttft_multiplier"
            :label="t('admin.settings.openaiAdmissionPolicy.relativeTTFT')"
            :min="1"
            :max="10"
            :step="0.1"
            suffix="x"
          />
          <NumberField
            v-model="policy.sticky.error_rate_threshold"
            :label="t('admin.settings.openaiAdmissionPolicy.errorRateThreshold')"
            :min="0"
            :max="1"
            :step="0.01"
          />
          <NumberField
            v-model="policy.sticky.consecutive_slow"
            :label="t('admin.settings.openaiAdmissionPolicy.consecutiveSlow')"
            :min="1"
            :max="64"
            :step="1"
          />
          <NumberField
            v-model="policy.sticky.slow_count"
            :label="t('admin.settings.openaiAdmissionPolicy.slowCount')"
            :min="1"
            :max="64"
            :step="1"
          />
          <NumberField
            v-model="policy.sticky.slow_window"
            :label="t('admin.settings.openaiAdmissionPolicy.slowWindow')"
            :min="1"
            :max="64"
            :step="1"
          />
          <NumberField
            v-model="policy.sticky.cooldown_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.cooldown')"
            :min="1"
            :max="86400"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.sticky.max_cooldown_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.maxCooldown')"
            :min="1"
            :max="604800"
            :step="1"
            suffix="s"
          />
          <label class="flex items-center justify-between gap-3 py-1">
            <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.availabilityFallback") }}</span>
            <Toggle
              v-model="policy.sticky.availability_fallback"
              :aria-label="t('admin.settings.openaiAdmissionPolicy.availabilityFallback')"
            />
          </label>
          <label class="flex items-center justify-between gap-3 py-1">
            <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.slowTTFTSessionMigration") }}</span>
            <Toggle
              v-model="policy.sticky.slow_ttft_session_migration_enabled"
              :aria-label="t('admin.settings.openaiAdmissionPolicy.slowTTFTSessionMigration')"
            />
          </label>
          <label class="flex items-center justify-between gap-3 py-1">
            <span class="field-label">{{ t("admin.settings.openaiAdmissionPolicy.errorRateGlobalCircuit") }}</span>
            <Toggle
              v-model="policy.sticky.error_rate_global_circuit_enabled"
              :aria-label="t('admin.settings.openaiAdmissionPolicy.errorRateGlobalCircuit')"
            />
          </label>
          <NumberField
            v-model="policy.rollout.shadow_log_sample_rate"
            :label="t('admin.settings.openaiAdmissionPolicy.shadowLogSampleRate')"
            :min="0"
            :max="1"
            :step="0.01"
          />
        </div>
      </details>

      <details class="policy-disclosure group">
        <summary class="policy-summary">
          <span>
            <span class="policy-summary-title">{{ t("admin.settings.openaiAdmissionPolicy.cacheTitle") }}</span>
            <span class="policy-summary-description">{{ t("admin.settings.openaiAdmissionPolicy.cacheDescription") }}</span>
          </span>
          <span class="flex items-center gap-3">
            <Toggle
              v-model="policy.cache_protection.enabled"
              :aria-label="t('admin.settings.openaiAdmissionPolicy.cacheProtectionEnabled')"
              @click.stop
            />
            <Icon name="chevronDown" size="sm" class="policy-chevron group-open:rotate-180" />
          </span>
        </summary>
        <div class="policy-grid" :class="!policy.cache_protection.enabled && 'opacity-50'">
          <NumberField
            v-model="policy.cache_protection.hot_session_min_cached_tokens"
            :disabled="!policy.cache_protection.enabled"
            :label="t('admin.settings.openaiAdmissionPolicy.hotCachedTokens')"
            :min="0"
            :max="100000000"
            :step="1"
          />
          <NumberField
            v-model="policy.cache_protection.hot_session_min_cache_hit_rate"
            :disabled="!policy.cache_protection.enabled"
            :label="t('admin.settings.openaiAdmissionPolicy.hotCacheHitRate')"
            :min="0"
            :max="1"
            :step="0.01"
          />
          <NumberField
            v-model="policy.cache_protection.hot_session_ttft_multiplier"
            :disabled="!policy.cache_protection.enabled"
            :label="t('admin.settings.openaiAdmissionPolicy.hotTTFTMultiplier')"
            :min="1"
            :max="10"
            :step="0.1"
            suffix="x"
          />
          <NumberField
            v-model="policy.cache_protection.cold_migration_samples_to_skip"
            :disabled="!policy.cache_protection.enabled"
            :label="t('admin.settings.openaiAdmissionPolicy.coldSamplesToSkip')"
            :min="0"
            :max="10"
            :step="1"
          />
          <NumberField
            v-model="policy.cache_protection.cache_telemetry_pending_seconds"
            :disabled="!policy.cache_protection.enabled"
            :label="t('admin.settings.openaiAdmissionPolicy.cacheTelemetryPending')"
            :min="1"
            :max="3600"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.migration.minimum_backup_residence_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.minimumBackupResidence')"
            :min="0"
            :max="86400"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.migration.migration_cooldown_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.migrationCooldown')"
            :min="0"
            :max="604800"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.migration.stable_backup_ttl_seconds"
            :label="t('admin.settings.openaiAdmissionPolicy.stableBackupTTL')"
            :min="30"
            :max="604800"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.migration.minimum_backup_health_samples"
            :label="t('admin.settings.openaiAdmissionPolicy.minimumBackupHealthSamples')"
            :min="0"
            :max="64"
            :step="1"
          />
          <NumberField
            v-model="policy.migration.maximum_backup_cost_multiplier"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumBackupCost')"
            :min="1"
            :max="10"
            :step="0.01"
            suffix="x"
          />
        </div>
      </details>

      <details class="policy-disclosure group">
        <summary class="policy-summary">
          <span>
            <span class="policy-summary-title">{{ t("admin.settings.openaiAdmissionPolicy.rollbackTitle") }}</span>
            <span class="policy-summary-description">{{ t("admin.settings.openaiAdmissionPolicy.rollbackDescription") }}</span>
          </span>
          <span class="flex items-center gap-3">
            <span class="locked-policy">
              {{ t("admin.settings.openaiAdmissionPolicy.rollbackUnavailable") }}
            </span>
            <Icon name="chevronDown" size="sm" class="policy-chevron group-open:rotate-180" />
          </span>
        </summary>
        <div class="policy-grid opacity-50">
          <NumberField
            v-model="policy.auto_rollback.evaluation_window_seconds"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.rollbackWindow')"
            :min="30"
            :max="86400"
            :step="1"
            suffix="s"
          />
          <NumberField
            v-model="policy.auto_rollback.minimum_requests"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.rollbackMinimumRequests')"
            :min="1"
            :max="1000000"
            :step="1"
          />
          <NumberField
            v-model="policy.auto_rollback.maximum_lease_loss_rate"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumLeaseLossRate')"
            :min="0"
            :max="1"
            :step="0.001"
          />
          <NumberField
            v-model="policy.auto_rollback.maximum_error_rate_increase"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumErrorRateIncrease')"
            :min="0"
            :max="1"
            :step="0.01"
          />
          <NumberField
            v-model="policy.auto_rollback.maximum_ttft_p95_multiplier"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumTTFTP95')"
            :min="1"
            :max="10"
            :step="0.1"
            suffix="x"
          />
          <NumberField
            v-model="policy.auto_rollback.maximum_cache_hit_rate_drop"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumCacheHitDrop')"
            :min="0"
            :max="1"
            :step="0.01"
          />
          <NumberField
            v-model="policy.auto_rollback.maximum_upstream_cost_rate_increase"
            :disabled="true"
            :label="t('admin.settings.openaiAdmissionPolicy.maximumCostIncrease')"
            :min="0"
            :max="10"
            :step="0.01"
          />
        </div>
      </details>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, ref, watch } from "vue";
import { useI18n } from "vue-i18n";
import Icon from "@/components/icons/Icon.vue";
import Select from "@/components/common/Select.vue";
import Toggle from "@/components/common/Toggle.vue";
import NumberField from "./OpenAIAdmissionNumberField.vue";
import type {
  OpenAIAdmissionPolicyMode,
  OpenAIAdmissionPolicySettings,
} from "@/api/admin/settings";
import { parseOpenAIAdmissionGroupAllowlist } from "@/api/admin/settings";

const policy = defineModel<OpenAIAdmissionPolicySettings>({ required: true });
const { t } = useI18n();

const modeOptions = computed<Array<{ value: OpenAIAdmissionPolicyMode; label: string }>>(() => [
  { value: "off", label: t("admin.settings.openaiAdmissionPolicy.modeOff") },
  { value: "shadow", label: t("admin.settings.openaiAdmissionPolicy.modeShadow") },
  { value: "active", label: t("admin.settings.openaiAdmissionPolicy.modeActive") },
]);

const modeNotice = computed(() => {
  switch (policy.value.mode) {
    case "shadow":
      return t("admin.settings.openaiAdmissionPolicy.shadowNotice");
    case "active":
      return t("admin.settings.openaiAdmissionPolicy.activeNotice");
    default:
      return t("admin.settings.openaiAdmissionPolicy.offNotice");
  }
});

const waitStrategyOptions = computed(() => [
  {
    value: "dynamic_reschedule",
    label: t("admin.settings.openaiAdmissionPolicy.waitDynamic"),
  },
  {
    value: "fixed_account",
    label: t("admin.settings.openaiAdmissionPolicy.waitFixed"),
  },
]);

const groupAllowlistDraft = ref("");
const groupAllowlistError = ref("");
watch(
  () => policy.value.rollout.group_allowlist,
  (groupIDs) => {
    groupAllowlistDraft.value = groupIDs.join(", ");
    groupAllowlistError.value = "";
  },
  { immediate: true, deep: true },
);

function validateGroupAllowlistDraft(): void {
  groupAllowlistError.value =
    parseOpenAIAdmissionGroupAllowlist(groupAllowlistDraft.value) === null
      ? t("admin.settings.openaiAdmissionPolicy.groupAllowlistInvalid")
      : "";
}

function commitGroupAllowlist(): boolean {
  const groupIDs = parseOpenAIAdmissionGroupAllowlist(groupAllowlistDraft.value);
  if (groupIDs === null) {
    validateGroupAllowlistDraft();
    return false;
  }
  groupAllowlistError.value = "";
  policy.value.rollout.group_allowlist = groupIDs;
  groupAllowlistDraft.value = policy.value.rollout.group_allowlist.join(", ");
  return true;
}

defineExpose({ validateAndCommit: commitGroupAllowlist });
</script>

<style scoped>
.field-label {
  @apply text-xs font-medium text-gray-600 dark:text-gray-400;
}

.field-suffix {
  @apply pointer-events-none absolute right-3 top-1/2 -translate-y-1/2 text-xs text-gray-400;
}

.policy-summary {
  @apply flex cursor-pointer list-none items-center justify-between gap-4 py-4 text-left;
}

.policy-summary::-webkit-details-marker {
  display: none;
}

.policy-summary-title {
  @apply block text-sm font-medium text-gray-800 dark:text-gray-200;
}

.policy-summary-description {
  @apply mt-0.5 block text-xs text-gray-500 dark:text-gray-400;
}

.policy-chevron {
  @apply shrink-0 text-gray-400 transition-transform;
}

.policy-grid {
  @apply grid grid-cols-1 gap-4 pb-5 md:grid-cols-2 xl:grid-cols-3;
}

.locked-policy {
  @apply inline-flex items-center border border-gray-200 bg-gray-50 px-2 py-1 text-xs text-gray-600 dark:border-dark-600 dark:bg-dark-800 dark:text-gray-300;
}
</style>
