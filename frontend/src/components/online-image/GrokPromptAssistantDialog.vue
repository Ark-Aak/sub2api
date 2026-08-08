<template>
  <BaseDialog
    :show="show"
    :title="t('onlineImage.grokAssistant.title')"
    width="wide"
    :close-on-escape="!generating"
    @close="close"
  >
    <div class="space-y-5" data-testid="grok-prompt-assistant">
      <div class="grid gap-3 sm:grid-cols-2">
        <div class="flex items-center gap-2 rounded-md border border-rose-200 bg-rose-50 px-3 py-2.5 text-sm text-rose-800 dark:border-rose-900 dark:bg-rose-950/30 dark:text-rose-200">
          <Icon name="fire" size="sm" class="shrink-0" />
          <span>{{ t('onlineImage.grokAssistant.adultModeEnabled') }}</span>
        </div>
        <div class="flex items-center gap-2 rounded-md border border-gray-200 bg-gray-50 px-3 py-2.5 text-sm text-gray-700 dark:border-dark-700 dark:bg-dark-900 dark:text-gray-300">
          <Icon name="key" size="sm" class="shrink-0" />
          <span>{{ t('onlineImage.grokAssistant.billingNotice') }}</span>
        </div>
      </div>

      <TextArea
        id="grok-prompt-brief"
        v-model="brief"
        :label="t('onlineImage.grokAssistant.brief')"
        :placeholder="t('onlineImage.grokAssistant.briefPlaceholder')"
        :rows="6"
        :disabled="generating"
        required
      />
      <p class="-mt-3 flex items-center gap-2 text-xs text-gray-500 dark:text-dark-400">
        <Icon name="brain" size="xs" class="shrink-0" />
        <span>{{ t('onlineImage.grokAssistant.characterOutputNotice') }}</span>
      </p>

      <div
        v-if="sourceImage"
        class="flex items-start gap-2 rounded-md border border-sky-300 bg-sky-50 px-3 py-2.5 text-sm text-sky-900 dark:border-sky-800 dark:bg-sky-950/30 dark:text-sky-200"
        role="status"
        data-testid="grok-source-upload-notice"
      >
        <Icon name="upload" size="sm" class="mt-0.5 shrink-0" />
        <span>{{ t(sourceImage.mode === 'inpaint' ? 'onlineImage.grokAssistant.inpaintSourceUploadNotice' : 'onlineImage.grokAssistant.imageToImageSourceUploadNotice') }}</span>
      </div>

      <div
        v-if="references.length"
        class="flex items-start gap-2 rounded-md border border-amber-300 bg-amber-50 px-3 py-2.5 text-sm text-amber-900 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-200"
        role="status"
        data-testid="grok-reference-upload-notice"
      >
        <Icon name="exclamationTriangle" size="sm" class="mt-0.5 shrink-0" />
        <span>{{ t('onlineImage.grokAssistant.referenceUploadNotice', { count: references.length }) }}</span>
      </div>

      <section class="border-y border-gray-200 py-4 dark:border-dark-700">
        <div class="mb-3 flex items-center justify-between gap-3">
          <h4 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('onlineImage.grokAssistant.credential') }}</h4>
          <button
            type="button"
            class="btn btn-secondary h-9 w-9 p-0"
            :title="t('onlineImage.grokAssistant.refreshCredentials')"
            :aria-label="t('onlineImage.grokAssistant.refreshCredentials')"
            :disabled="credentialsLoading || generating"
            data-testid="refresh-grok-credentials"
            @click="loadCredentials"
          >
            <Icon name="refresh" size="sm" :class="credentialsLoading ? 'animate-spin' : ''" />
          </button>
        </div>

        <div class="grid grid-cols-2 border border-gray-200 bg-gray-50 p-1 dark:border-dark-600 dark:bg-dark-900" role="radiogroup" :aria-label="t('onlineImage.grokAssistant.credential')">
          <button
            type="button"
            class="min-h-9 px-3 py-1.5 text-sm font-medium transition-colors"
            :class="credentialMode === 'existing' ? 'bg-white text-primary-700 shadow-sm dark:bg-dark-700 dark:text-primary-300' : 'text-gray-600 dark:text-gray-400'"
            :aria-checked="credentialMode === 'existing'"
            :disabled="generating || !grokKeys.length"
            role="radio"
            data-testid="credential-existing"
            @click="credentialMode = 'existing'"
          >
            {{ t('onlineImage.grokAssistant.useExistingKey') }}
          </button>
          <button
            type="button"
            class="min-h-9 px-3 py-1.5 text-sm font-medium transition-colors"
            :class="credentialMode === 'create' ? 'bg-white text-primary-700 shadow-sm dark:bg-dark-700 dark:text-primary-300' : 'text-gray-600 dark:text-gray-400'"
            :aria-checked="credentialMode === 'create'"
            :disabled="generating || !grokGroups.length"
            role="radio"
            data-testid="credential-create"
            @click="credentialMode = 'create'"
          >
            {{ t('onlineImage.grokAssistant.createKey') }}
          </button>
        </div>

        <div v-if="credentialsLoading" class="flex min-h-24 items-center justify-center">
          <LoadingSpinner size="md" />
        </div>
        <div v-else class="mt-4">
          <div v-if="credentialMode === 'existing'">
            <label class="input-label" for="grok-prompt-api-key">{{ t('onlineImage.grokAssistant.apiKey') }}</label>
            <Select
              id="grok-prompt-api-key"
              v-model="selectedKeyID"
              :options="keyOptions"
              searchable
              :disabled="generating"
              :placeholder="t('onlineImage.grokAssistant.selectKey')"
              data-testid="grok-key-select"
            />
          </div>
          <div v-else>
            <label class="input-label" for="grok-prompt-group">{{ t('onlineImage.grokAssistant.grokGroup') }}</label>
            <Select
              id="grok-prompt-group"
              v-model="selectedGroupID"
              :options="groupOptions"
              searchable
              :disabled="generating"
              :placeholder="t('onlineImage.grokAssistant.selectGroup')"
              data-testid="grok-group-select"
            />
            <p class="input-hint mt-1.5">{{ t('onlineImage.grokAssistant.autoCreateHint') }}</p>
          </div>
        </div>

        <p v-if="!credentialsLoading && !grokKeys.length && !grokGroups.length" class="mt-3 text-sm text-red-600 dark:text-red-400">
          {{ t('onlineImage.grokAssistant.noCredentials') }}
        </p>
      </section>

      <div v-if="error" class="flex items-start gap-2 rounded-md border border-red-300 bg-red-50 px-3 py-2.5 text-sm text-red-800 dark:border-red-800 dark:bg-red-950/30 dark:text-red-200" role="alert">
        <Icon name="exclamationCircle" size="sm" class="mt-0.5 shrink-0" />
        <span class="break-words">{{ error }}</span>
      </div>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" :disabled="generating" @click="close">{{ t('common.cancel') }}</button>
      <button
        type="button"
        class="btn btn-primary"
        :disabled="!canGenerate"
        data-testid="generate-grok-prompt"
        @click="generate"
      >
        <Icon name="sparkles" size="sm" :class="generating ? 'animate-pulse' : ''" />
        <span>{{ generating ? t('onlineImage.grokAssistant.generating') : t('onlineImage.grokAssistant.generate') }}</span>
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { keysAPI } from '@/api/keys'
import { userGroupsAPI } from '@/api/groups'
import { generateNovelAIPrompt } from '@/api/grokPromptAssistant'
import type { GeneratedNovelAIPrompt, GrokPromptSourceImage } from '@/api/grokPromptAssistant'
import BaseDialog from '@/components/common/BaseDialog.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import Select from '@/components/common/Select.vue'
import TextArea from '@/components/common/TextArea.vue'
import Icon from '@/components/icons/Icon.vue'
import type { ApiKey, Group } from '@/types'
import type { NovelAIPreciseReferenceAsset } from '@/utils/novelAIImageInputs'

type CredentialMode = 'existing' | 'create'

const props = defineProps<{
  show: boolean
  sourceImage: GrokPromptSourceImage | null
  references: NovelAIPreciseReferenceAsset[]
}>()

const emit = defineEmits<{
  close: []
  apply: [prompt: GeneratedNovelAIPrompt]
}>()

const promptBriefStorageKey = 'sub2api:online-images:grok-prompt-assistant-brief'
const { t } = useI18n()
const brief = ref(loadCachedBrief())
const grokKeys = ref<ApiKey[]>([])
const grokGroups = ref<Group[]>([])
const credentialMode = ref<CredentialMode>('existing')
const selectedKeyID = ref<string | number | boolean | null>('')
const selectedGroupID = ref<string | number | boolean | null>('')
const credentialsLoading = ref(false)
const generating = ref(false)
const error = ref('')
let activeController: AbortController | null = null

const keyOptions = computed(() => grokKeys.value.map(key => ({
  value: key.id,
  label: `${key.name} · ${key.group?.name || t('onlineImage.grokAssistant.grokGroup')} · ${maskKey(key.key)}`,
})))
const groupOptions = computed(() => grokGroups.value.map(group => ({ value: group.id, label: group.name })))
const selectedKey = computed(() => grokKeys.value.find(key => key.id === Number(selectedKeyID.value)) || null)
const selectedGroup = computed(() => grokGroups.value.find(group => group.id === Number(selectedGroupID.value)) || null)
const canGenerate = computed(() => (
  !credentialsLoading.value
  && !generating.value
  && Boolean(brief.value.trim())
  && (credentialMode.value === 'existing' ? Boolean(selectedKey.value) : Boolean(selectedGroup.value))
))

watch(() => props.show, show => {
  if (!show) return
  error.value = ''
  void loadCredentials()
}, { immediate: true })

watch(brief, value => cacheBrief(value))

async function loadCredentials() {
  credentialsLoading.value = true
  error.value = ''
  try {
    const [keys, groups] = await Promise.all([loadAllActiveKeys(), userGroupsAPI.getAvailable()])
    grokKeys.value = keys.filter(key => key.group?.platform === 'grok')
    grokGroups.value = groups.filter(group => group.platform === 'grok' && group.status === 'active')

    if (!grokKeys.value.some(key => key.id === Number(selectedKeyID.value))) {
      selectedKeyID.value = grokKeys.value[0]?.id || ''
    }
    if (!grokGroups.value.some(group => group.id === Number(selectedGroupID.value))) {
      selectedGroupID.value = grokGroups.value[0]?.id || ''
    }
    if (!grokKeys.value.length && grokGroups.value.length) credentialMode.value = 'create'
    if (grokKeys.value.length && credentialMode.value === 'existing') selectedKeyID.value = grokKeys.value[0].id
  } catch (cause) {
    error.value = errorMessage(cause, t('onlineImage.grokAssistant.loadCredentialsFailed'))
  } finally {
    credentialsLoading.value = false
  }
}

async function loadAllActiveKeys(): Promise<ApiKey[]> {
  const keys: ApiKey[] = []
  let page = 1
  let pages = 1
  do {
    const result = await keysAPI.list(page, 100, { status: 'active' })
    keys.push(...result.items)
    pages = Math.max(1, result.pages || 1)
    page += 1
  } while (page <= pages)
  return keys
}

async function generate() {
  if (!canGenerate.value) return
  generating.value = true
  error.value = ''
  activeController = new AbortController()
  try {
    let apiKey = selectedKey.value
    if (credentialMode.value === 'create') {
      if (!selectedGroup.value) throw new Error(t('onlineImage.grokAssistant.selectGroup'))
      apiKey = await keysAPI.create(t('onlineImage.grokAssistant.autoKeyName'), selectedGroup.value.id)
      apiKey.group = selectedGroup.value
      grokKeys.value = [apiKey, ...grokKeys.value]
      selectedKeyID.value = apiKey.id
      credentialMode.value = 'existing'
    }
    if (!apiKey?.key) throw new Error(t('onlineImage.grokAssistant.selectKey'))

    const result = await generateNovelAIPrompt({
      apiKey: apiKey.key,
      brief: brief.value,
      sourceImage: props.sourceImage || undefined,
      references: props.references.map(reference => ({
        dataURL: reference.dataURL,
        description: reference.description,
        strength: reference.strength,
        fidelity: reference.fidelity,
      })),
      signal: activeController.signal,
    })
    emit('apply', result)
    emit('close')
  } catch (cause) {
    if (!(cause instanceof DOMException && cause.name === 'AbortError')) {
      error.value = errorMessage(cause, t('onlineImage.grokAssistant.generationFailed'))
    }
  } finally {
    activeController = null
    generating.value = false
  }
}

function close() {
  if (!generating.value) emit('close')
}

function maskKey(key: string) {
  const value = String(key || '')
  if (value.length <= 12) return value
  return `${value.slice(0, 6)}…${value.slice(-4)}`
}

function loadCachedBrief() {
  try {
    return globalThis.localStorage?.getItem(promptBriefStorageKey) || ''
  } catch {
    return ''
  }
}

function cacheBrief(value: string) {
  try {
    if (value) globalThis.localStorage?.setItem(promptBriefStorageKey, value)
    else globalThis.localStorage?.removeItem(promptBriefStorageKey)
  } catch {
    // Keep the in-memory draft when browser storage is unavailable.
  }
}

function errorMessage(cause: unknown, fallback: string) {
  if (cause && typeof cause === 'object' && 'message' in cause) {
    const message = String((cause as { message?: unknown }).message || '').trim()
    if (message) return message
  }
  return fallback
}

onBeforeUnmount(() => activeController?.abort())
</script>
