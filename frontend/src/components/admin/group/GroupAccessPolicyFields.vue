<template>
  <section class="space-y-4 border-t border-gray-200 pt-4 dark:border-dark-700">
    <div>
      <h4 class="text-sm font-medium text-gray-700 dark:text-gray-300">
        {{ t('admin.groups.accessPolicy.title') }}
      </h4>
      <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
        {{ t('admin.groups.accessPolicy.hint') }}
      </p>
    </div>

    <div class="grid gap-4 sm:grid-cols-2">
      <div class="flex items-start justify-between gap-3">
        <div>
          <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.accessPolicy.defaultGroup') }}
          </label>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ status === 'active'
              ? t('admin.groups.accessPolicy.defaultGroupHint')
              : t('admin.groups.accessPolicy.defaultGroupInactiveHint') }}
          </p>
        </div>
        <Toggle v-model="isDefault" />
      </div>

      <div class="flex items-start justify-between gap-3">
        <div>
          <label class="text-sm font-medium text-gray-700 dark:text-gray-300">
            {{ t('admin.groups.accessPolicy.sessionIsolation') }}
          </label>
          <p class="mt-1 text-xs text-gray-500 dark:text-gray-400">
            {{ t('admin.groups.accessPolicy.sessionIsolationHint') }}
          </p>
        </div>
        <Toggle v-model="sessionIsolationEnabled" />
      </div>
    </div>

    <div v-if="protocolOptions.length > 0">
      <label class="input-label">{{ t('admin.groups.accessPolicy.clientProtocols') }}</label>
      <div class="grid gap-2 sm:grid-cols-2">
        <label
          v-for="option in protocolOptions"
          :key="option.value"
          class="flex cursor-pointer items-start gap-2 rounded-md border border-gray-200 px-3 py-2 text-sm dark:border-dark-600"
        >
          <input
            type="checkbox"
            class="mt-0.5 h-4 w-4 rounded border-gray-300 text-primary-600 focus:ring-primary-500"
            :checked="allowedClientProtocols.includes(option.value)"
            @change="toggleProtocol(option.value, ($event.target as HTMLInputElement).checked)"
          />
          <span>
            <span class="block font-medium text-gray-700 dark:text-gray-300">{{ option.label }}</span>
            <span class="mt-0.5 block text-xs text-gray-500 dark:text-gray-400">{{ option.hint }}</span>
          </span>
        </label>
      </div>
      <p class="input-hint">{{ t('admin.groups.accessPolicy.clientProtocolsHint') }}</p>
    </div>

    <div>
      <label class="input-label">{{ t('admin.groups.accessPolicy.unavailableFallback') }}</label>
      <Select
        v-model="unavailableFallbackGroupId"
        :options="fallbackOptions"
        :placeholder="t('admin.groups.accessPolicy.noFallback')"
        :searchable="true"
        :clearable="true"
        :search-placeholder="t('admin.groups.searchGroups')"
      >
        <template #selected="{ option }">
          <GroupBadge
            v-if="option"
            :name="(option as unknown as FallbackOption).label"
            :platform="(option as unknown as FallbackOption).platform"
            :subscription-type="(option as unknown as FallbackOption).subscriptionType"
            :rate-multiplier="(option as unknown as FallbackOption).rateMultiplier"
          />
          <span v-else class="text-gray-400">{{ t('admin.groups.accessPolicy.noFallback') }}</span>
        </template>
        <template #option="{ option, selected }">
          <GroupOptionItem
            :name="(option as unknown as FallbackOption).label"
            :platform="(option as unknown as FallbackOption).platform"
            :subscription-type="(option as unknown as FallbackOption).subscriptionType"
            :rate-multiplier="(option as unknown as FallbackOption).rateMultiplier"
            :description="(option as unknown as FallbackOption).description"
            :selected="selected"
          />
        </template>
      </Select>
      <p class="input-hint">{{ t('admin.groups.accessPolicy.unavailableFallbackHint') }}</p>
    </div>
  </section>
</template>

<script setup lang="ts">
import { computed, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AdminGroup, GroupClientProtocol, GroupPlatform, SubscriptionType } from '@/types'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import GroupBadge from '@/components/common/GroupBadge.vue'
import GroupOptionItem from '@/components/common/GroupOptionItem.vue'
import {
  defaultGroupClientProtocols,
  setGroupClientProtocol,
  supportedGroupClientProtocols
} from '@/utils/groupClientProtocols'

interface Props {
  platform: GroupPlatform
  status: 'active' | 'inactive'
  groups: AdminGroup[]
  currentGroupId?: number | null
}

interface FallbackOption extends Record<string, unknown> {
  value: number
  label: string
  description: string | null
  platform: GroupPlatform
  subscriptionType: SubscriptionType
  rateMultiplier: number
}

const props = withDefaults(defineProps<Props>(), {
  groups: () => [],
  currentGroupId: null
})
const isDefault = defineModel<boolean>('isDefault', { required: true })
const sessionIsolationEnabled = defineModel<boolean>('sessionIsolationEnabled', { required: true })
const unavailableFallbackGroupId = defineModel<number | null>('unavailableFallbackGroupId', { required: true })
const allowedClientProtocols = defineModel<GroupClientProtocol[]>('allowedClientProtocols', { required: true })
const { t } = useI18n()

const protocolOptions = computed(() =>
  supportedGroupClientProtocols(props.platform).map(value => ({
    value,
    label: t(`admin.groups.accessPolicy.protocols.${value}.label`),
    hint: t(`admin.groups.accessPolicy.protocols.${value}.hint`)
  }))
)

const fallbackOptions = computed<FallbackOption[]>(() =>
  props.groups
    .filter(group =>
      group.id !== props.currentGroupId &&
      group.platform === props.platform &&
      group.status === 'active' &&
      group.subscription_type !== 'subscription'
    )
    .map(group => ({
      value: group.id,
      label: group.name,
      description: group.description,
      platform: group.platform,
      subscriptionType: group.subscription_type,
      rateMultiplier: group.rate_multiplier
    }))
)

function toggleProtocol(protocol: GroupClientProtocol, enabled: boolean) {
  allowedClientProtocols.value = setGroupClientProtocol(
    allowedClientProtocols.value,
    protocol,
    enabled
  )
}

watch(() => props.platform, platform => {
  if (props.currentGroupId != null) return
  allowedClientProtocols.value = defaultGroupClientProtocols(platform)
  unavailableFallbackGroupId.value = null
})
</script>
