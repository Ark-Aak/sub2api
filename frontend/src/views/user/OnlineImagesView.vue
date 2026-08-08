<template>
  <AppLayout>
    <div class="mx-auto max-w-[1800px]" data-testid="online-images-page">
      <div v-if="modelsLoading && models.length === 0" class="border-y border-gray-200 py-20 text-center dark:border-dark-700">
        <LoadingSpinner size="lg" />
        <p class="mt-3 text-sm text-gray-500 dark:text-dark-400">{{ t('onlineImage.loadingModels') }}</p>
      </div>

      <div v-else-if="modelsError && models.length === 0" class="border-y border-gray-200 py-16 text-center dark:border-dark-700">
        <Icon name="exclamationCircle" size="xl" class="mx-auto text-red-500" />
        <p class="mt-3 text-sm text-gray-600 dark:text-gray-300">{{ modelsError }}</p>
        <button type="button" class="btn btn-secondary mt-4" @click="loadModels">{{ t('common.retry') }}</button>
      </div>

      <div v-else-if="models.length === 0" class="border-y border-gray-200 py-16 text-center dark:border-dark-700">
        <Icon name="sparkles" size="xl" class="mx-auto text-gray-400 dark:text-dark-500" />
        <p class="mt-3 font-medium text-gray-800 dark:text-gray-200">{{ t('onlineImage.noModels') }}</p>
      </div>

      <div v-else class="grid min-w-0 gap-5 xl:grid-cols-[minmax(330px,400px)_minmax(380px,1fr)_280px]">
        <form class="card min-w-0 self-start p-5" data-testid="online-image-form" @submit.prevent="generate">
          <div class="flex items-end gap-2">
            <div class="min-w-0 flex-1">
              <label class="input-label" for="online-image-model">{{ t('onlineImage.model') }}</label>
              <Select
                id="online-image-model"
                v-model="selectedModelKey"
                :options="modelOptions"
                searchable
                :disabled="generating"
                :placeholder="t('onlineImage.selectModel')"
                @change="onModelChange"
              >
                <template #selected="{ option }">
                  <span v-if="option" class="flex min-w-0 items-center gap-2" data-testid="selected-model-option">
                    <PlatformIcon
                      :platform="(option as unknown as ModelOption).platform"
                      size="md"
                      class="text-gray-700 dark:text-gray-200"
                    />
                    <span class="min-w-0 flex-1 truncate">
                      <span class="font-medium">{{ (option as unknown as ModelOption).model }}</span>
                      <span class="text-gray-500 dark:text-dark-400"> · {{ (option as unknown as ModelOption).groupName }}</span>
                    </span>
                    <span
                      v-if="(option as unknown as ModelOption).legacy"
                      class="shrink-0 border border-amber-300 bg-amber-50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300"
                      :title="t('onlineImage.novelai.legacyHint')"
                      data-testid="selected-model-legacy-badge"
                    >{{ t('onlineImage.novelai.legacyBadge') }}</span>
                  </span>
                  <span v-else class="text-gray-400">{{ t('onlineImage.selectModel') }}</span>
                </template>
                <template #option="{ option, selected }">
                  <div class="flex min-w-0 flex-1 items-center gap-3" data-testid="model-option">
                    <span class="flex h-8 w-8 shrink-0 items-center justify-center rounded border border-gray-200 bg-gray-50 text-gray-700 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-200">
                      <PlatformIcon :platform="(option as unknown as ModelOption).platform" size="md" />
                    </span>
                    <span class="min-w-0 flex-1 text-left">
                      <span class="block truncate font-medium text-gray-800 dark:text-gray-100">{{ (option as unknown as ModelOption).model }}</span>
                      <span class="mt-0.5 block truncate text-xs text-gray-500 dark:text-dark-400">
                        {{ platformLabel((option as unknown as ModelOption).platform) }} · {{ (option as unknown as ModelOption).groupName }}
                      </span>
                    </span>
                    <span
                      v-if="(option as unknown as ModelOption).legacy"
                      class="shrink-0 border border-amber-300 bg-amber-50 px-1.5 py-0.5 text-[10px] font-semibold text-amber-700 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-300"
                      :title="t('onlineImage.novelai.legacyHint')"
                      data-testid="model-legacy-badge"
                    >{{ t('onlineImage.novelai.legacyBadge') }}</span>
                    <Icon v-if="selected" name="check" size="sm" class="shrink-0 text-primary-500" :stroke-width="2" />
                  </div>
                </template>
              </Select>
            </div>
            <button
              type="button"
              class="btn btn-secondary h-[42px] w-[42px] shrink-0 p-0"
              :disabled="modelsLoading || generating"
              :title="t('onlineImage.refreshModels')"
              :aria-label="t('onlineImage.refreshModels')"
              data-testid="refresh-models"
              @click="loadModels"
            >
              <Icon name="refresh" size="sm" :class="modelsLoading ? 'animate-spin' : ''" />
            </button>
          </div>

          <dl v-if="selectedModel" class="mt-3 grid grid-cols-2 gap-3 border-y border-gray-200 py-2.5 text-xs dark:border-dark-700">
            <div class="min-w-0">
              <dt class="text-gray-500 dark:text-dark-400">{{ t('onlineImage.platform') }}</dt>
              <dd class="mt-0.5 truncate font-medium text-gray-800 dark:text-gray-200">{{ platformLabel(selectedModel.platform) }}</dd>
            </div>
            <div class="min-w-0">
              <dt class="text-gray-500 dark:text-dark-400">{{ t('onlineImage.group') }}</dt>
              <dd class="mt-0.5 truncate font-medium text-gray-800 dark:text-gray-200">{{ selectedModel.group_name }}</dd>
            </div>
          </dl>

          <NovelAIImageModePanel
            v-if="isNovelAI"
            ref="modePanelRef"
            v-model="generationMode"
            v-model:source="sourceImage"
            v-model:mask-data-url="maskDataURL"
            v-model:strength="imageToImageStrength"
            class="mt-4"
            :disabled="generating"
            @error="handleImageInputError"
          />

          <div v-if="isNovelAI" class="mt-4 space-y-5" data-testid="novelai-basic-options">
            <div v-if="generationMode !== 'inpaint'">
              <p class="input-label">{{ t('onlineImage.novelai.dimensions') }}</p>
              <div class="grid grid-cols-2 gap-2 sm:grid-cols-4" role="radiogroup" :aria-label="t('onlineImage.novelai.dimensions')">
                <button
                  v-for="preset in dimensionPresets"
                  :key="preset.value"
                  type="button"
                  class="min-h-14 rounded border px-2 py-2 text-center text-xs transition-colors"
                  :class="dimensionPreset === preset.value ? 'border-primary-500 bg-primary-50 text-primary-700 dark:bg-primary-950/30 dark:text-primary-300' : 'border-gray-200 text-gray-600 hover:bg-gray-50 dark:border-dark-600 dark:text-gray-300 dark:hover:bg-dark-700'"
                  :aria-checked="dimensionPreset === preset.value"
                  :data-testid="`dimension-${preset.value}`"
                  role="radio"
                  :disabled="generating"
                  @click="applyDimensionPreset(preset.value)"
                >
                  <span class="block font-medium">{{ preset.label }}</span>
                  <span v-if="preset.width" class="mt-0.5 block tabular-nums text-[10px] opacity-70">{{ preset.width }} × {{ preset.height }}</span>
                </button>
              </div>
              <div v-if="dimensionPreset === 'custom'" class="mt-3 grid grid-cols-2 gap-3" data-testid="custom-dimensions">
                <Input id="novelai-width" v-model="novelAI.width" type="number" :label="t('onlineImage.novelai.width')" :disabled="generating" />
                <Input id="novelai-height" v-model="novelAI.height" type="number" :label="t('onlineImage.novelai.height')" :disabled="generating" />
              </div>
              <p v-if="dimensionError" class="mt-2 text-xs text-red-600 dark:text-red-400">{{ dimensionError }}</p>
            </div>

            <div>
              <div class="mb-2 flex items-center justify-between gap-3">
                <label class="input-label mb-0" for="novelai-steps">{{ t('onlineImage.novelai.steps') }}</label>
                <span class="min-w-8 text-right text-sm font-semibold tabular-nums text-gray-800 dark:text-gray-200">{{ novelAI.steps }}</span>
              </div>
              <input
                id="novelai-steps"
                v-model.number="novelAI.steps"
                type="range"
                min="1"
                max="50"
                step="1"
                class="h-2 w-full cursor-pointer accent-primary-600"
                :disabled="generating"
              />
            </div>
          </div>

          <div class="mt-5 space-y-3" data-testid="prompt-fields">
            <div>
              <div class="mb-1.5 flex items-center justify-between gap-3">
                <label class="input-label mb-0" for="online-image-prompt">{{ t('onlineImage.positivePrompt') }}</label>
                <button
                  v-if="isNovelAI"
                  type="button"
                  class="btn btn-secondary min-h-8 px-2.5 py-1 text-xs"
                  :disabled="generating"
                  data-testid="open-grok-prompt-assistant"
                  @click="grokPromptAssistantOpen = true"
                >
                  <Icon name="sparkles" size="xs" />
                  <span>{{ t('onlineImage.grokAssistant.open') }}</span>
                </button>
              </div>
              <TextArea
                id="online-image-prompt"
                v-model="prompt"
                :placeholder="t('onlineImage.promptPlaceholder')"
                :rows="5"
                :disabled="generating"
                required
              />
            </div>
            <TextArea
              v-if="isNovelAI"
              id="online-image-negative-prompt"
              v-model="novelAI.negativePrompt"
              :label="t('onlineImage.negativePrompt')"
              :placeholder="t('onlineImage.negativePromptPlaceholder')"
              :rows="3"
              :disabled="generating"
            />
          </div>

          <NovelAIReferenceStrip
            v-if="supportsPreciseReferences"
            v-model="preciseReferences"
            class="mt-4"
            :disabled="generating"
            @error="handleImageInputError"
          />

          <div
            v-if="highStrengthStyleInpaintReferences.length"
            class="mt-3 flex items-start gap-2 border-y border-amber-300 bg-amber-50 px-3 py-2.5 text-xs text-amber-800 dark:border-amber-800 dark:bg-amber-950/30 dark:text-amber-200"
            role="alert"
            data-testid="style-reference-inpaint-warning"
          >
            <Icon name="exclamationTriangle" size="sm" class="mt-0.5 shrink-0" />
            <span>{{ t('onlineImage.novelai.references.inpaintHighStrengthWarning', { threshold: highStyleReferenceStrength.toFixed(2) }) }}</span>
          </div>

          <section v-if="supportsCharacters" class="mt-4 border-y border-gray-200 py-4 dark:border-dark-700" data-testid="novelai-characters">
            <div class="flex items-center justify-between gap-3">
              <div>
                <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('onlineImage.novelai.characters.title') }}</h3>
                <p class="mt-0.5 text-xs text-gray-500 dark:text-dark-400">{{ t('onlineImage.novelai.characters.count', { count: novelAI.characters.length, max: maxNovelAICharacters }) }}</p>
              </div>
              <button type="button" class="btn btn-secondary px-3 py-2" :disabled="generating || novelAI.characters.length >= maxNovelAICharacters" data-testid="add-character" @click="addCharacter">
                <Icon name="plus" size="sm" /><span>{{ t('onlineImage.novelai.characters.add') }}</span>
              </button>
            </div>

            <div v-for="(character, index) in novelAI.characters" :key="character.id" class="mt-4 border-t border-gray-200 pt-4 dark:border-dark-700" :data-testid="`character-${index}`">
              <div class="flex items-center justify-between gap-3">
                <p class="text-sm font-medium text-gray-800 dark:text-gray-200">{{ t('onlineImage.novelai.characters.item', { index: index + 1 }) }}</p>
                <button type="button" class="btn btn-secondary h-9 w-9 p-0 text-red-600" :title="t('onlineImage.novelai.characters.remove')" @click="removeCharacter(index)"><Icon name="trash" size="sm" /></button>
              </div>
              <div class="mt-3 grid grid-cols-3 rounded border border-gray-200 p-1 dark:border-dark-600" role="group" :aria-label="t('onlineImage.novelai.characters.gender')">
                <button
                  v-for="gender in characterGenderOptions"
                  :key="gender.value"
                  type="button"
                  class="rounded px-2 py-1.5 text-xs font-medium"
                  :class="character.gender === gender.value ? 'bg-primary-600 text-white' : 'text-gray-600 dark:text-gray-300'"
                  :aria-pressed="character.gender === gender.value"
                  @click="character.gender = gender.value"
                >{{ gender.label }}</button>
              </div>
              <div class="mt-3 space-y-3">
                <TextArea :id="`novelai-character-${index}-prompt`" v-model="character.prompt" :label="t('onlineImage.positivePrompt')" :placeholder="t('onlineImage.novelai.characters.promptPlaceholder')" :rows="3" :disabled="generating" />
                <TextArea :id="`novelai-character-${index}-negative-prompt`" v-model="character.negativePrompt" :label="t('onlineImage.negativePrompt')" :placeholder="t('onlineImage.novelai.characters.negativePromptPlaceholder')" :rows="2" :disabled="generating" />
              </div>
            </div>
          </section>

          <details class="group mt-5 border-y border-gray-200 dark:border-dark-700" data-testid="advanced-options">
            <summary class="flex cursor-pointer list-none items-center justify-between gap-3 py-3 text-sm font-medium text-gray-800 dark:text-gray-200">
              <span class="flex items-center gap-2"><Icon name="cog" size="sm" />{{ t('onlineImage.advancedOptions') }}</span>
              <Icon name="chevronDown" size="sm" class="transition-transform group-open:rotate-180" />
            </summary>

            <div class="space-y-5 pb-5 pt-1">
              <Input id="online-image-count" v-model="count" type="number" :label="t('onlineImage.count')" :disabled="generating" />

              <div v-if="isOpenAI" class="grid grid-cols-2 gap-3" data-testid="openai-image-options">
                <div>
                  <label class="input-label" for="online-image-size">{{ t('onlineImage.size') }}</label>
                  <Select id="online-image-size" v-model="openAI.size" :options="openAISizeOptions" :disabled="generating" />
                </div>
                <div>
                  <label class="input-label" for="online-image-quality">{{ t('onlineImage.quality') }}</label>
                  <Select id="online-image-quality" v-model="openAI.quality" :options="qualityOptions" :disabled="generating" />
                </div>
                <div>
                  <label class="input-label" for="online-image-background">{{ t('onlineImage.background') }}</label>
                  <Select id="online-image-background" v-model="openAI.background" :options="backgroundOptions" :disabled="generating" />
                </div>
                <div>
                  <label class="input-label" for="online-image-output-format">{{ t('onlineImage.outputFormat') }}</label>
                  <Select id="online-image-output-format" v-model="openAI.outputFormat" :options="outputFormatOptions" :disabled="generating" />
                </div>
              </div>

              <div v-if="isNovelAI" class="space-y-5" data-testid="novelai-advanced-options">
                <div v-if="generationMode !== 'text-to-image'" class="grid grid-cols-2 gap-3" data-testid="novelai-edit-options">
                  <Input v-if="generationMode === 'image-to-image'" id="novelai-img2img-noise" v-model="imageToImageNoise" type="number" :label="t('onlineImage.novelai.source.noise')" :disabled="generating" />
                  <Input v-if="generationMode === 'inpaint'" id="novelai-inpaint-strength" v-model="inpaintStrength" type="number" :label="t('onlineImage.novelai.inpaint.strength')" :disabled="generating" />
                </div>

                <div class="grid gap-4 sm:grid-cols-2">
                  <div>
                    <label class="input-label" for="novelai-sampler">{{ t('onlineImage.novelai.sampler') }}</label>
                    <Select id="novelai-sampler" v-model="novelAI.sampler" :options="samplerOptions" :disabled="generating" />
                    <p class="input-hint mt-1.5">{{ samplerDescription }}</p>
                  </div>
                  <div>
                    <label class="input-label" for="novelai-noise-schedule">{{ t('onlineImage.novelai.noiseSchedule') }}</label>
                    <Select id="novelai-noise-schedule" v-model="novelAI.noiseSchedule" :options="noiseScheduleOptions" :disabled="generating" />
                    <p class="input-hint mt-1.5">{{ noiseScheduleDescription }}</p>
                  </div>
                </div>

                <div class="grid grid-cols-2 gap-3">
                  <Input id="novelai-cfg-scale" v-model="novelAI.cfgScale" type="number" :label="t('onlineImage.novelai.cfgScale')" :disabled="generating" />
                  <Input id="novelai-cfg-rescale" v-model="novelAI.cfgRescale" type="number" :label="t('onlineImage.novelai.cfgRescale')" :disabled="generating" />
                  <Input id="novelai-seed" v-model="novelAI.seed" type="number" :label="t('onlineImage.novelai.seed')" :placeholder="t('onlineImage.novelai.randomSeed')" :disabled="generating" />
                  <div>
                    <label class="input-label" for="novelai-uc-preset">{{ t('onlineImage.novelai.ucPreset') }}</label>
                    <Select id="novelai-uc-preset" v-model="novelAI.ucPreset" :options="ucPresetOptions" :disabled="generating" />
                  </div>
                </div>

                <div class="grid gap-3 sm:grid-cols-2">
                  <label class="flex items-center justify-between gap-3 text-sm text-gray-700 dark:text-gray-300"><span>{{ t('onlineImage.novelai.qualityTags') }}</span><Toggle v-model="novelAI.qualityTags" /></label>
                  <label class="flex items-center justify-between gap-3 text-sm text-gray-700 dark:text-gray-300"><span>{{ t('onlineImage.novelai.smea') }}</span><Toggle v-model="novelAI.smea" /></label>
                  <label class="flex items-center justify-between gap-3 text-sm text-gray-700 dark:text-gray-300" :class="!novelAI.smea ? 'opacity-50' : ''"><span>{{ t('onlineImage.novelai.smeaDyn') }}</span><Toggle :model-value="novelAI.smeaDyn" @update:model-value="setSMEADyn" /></label>
                </div>
              </div>
            </div>
          </details>

          <p v-if="generationInputError" class="mt-3 text-xs text-red-600 dark:text-red-400" data-testid="generation-input-error">{{ generationInputError }}</p>
          <button type="submit" class="btn btn-primary mt-5 w-full" :disabled="generating || !selectedModel || !prompt.trim() || Boolean(dimensionError) || Boolean(generationInputError)" data-testid="generate-images">
            <Icon :name="generating ? 'refresh' : 'sparkles'" size="sm" :class="generating ? 'animate-spin' : ''" />
            <span>{{ generateButtonLabel }}</span>
          </button>
        </form>

        <section class="min-w-0" aria-live="polite" data-testid="online-image-results">
          <div class="mb-3 flex min-h-10 flex-wrap items-center justify-between gap-3">
            <div class="min-w-0">
              <p v-if="selectedHistory" class="truncate text-sm font-semibold text-gray-900 dark:text-white">{{ selectedHistory.model }}</p>
              <p v-if="selectedHistory" class="truncate text-xs text-gray-500 dark:text-dark-400">{{ formatHistoryTime(selectedHistory.createdAt) }}</p>
            </div>
            <div v-if="selectedHistory" class="flex flex-wrap items-center justify-end gap-2">
              <button
                v-if="canReuseDisplayedImage"
                type="button"
                class="btn btn-secondary h-10 px-3 text-xs"
                :disabled="generating || preparingSource"
                :title="t('onlineImage.novelai.source.useDisplayedForImageToImage')"
                data-testid="use-displayed-for-img2img"
                @click="reuseDisplayedImage('image-to-image')"
              >
                <Icon :name="preparingSource ? 'refresh' : 'sparkles'" size="sm" :class="preparingSource ? 'animate-spin' : ''" />
                <span>{{ t('onlineImage.novelai.source.useDisplayedForImageToImage') }}</span>
              </button>
              <button
                v-if="canReuseDisplayedImage"
                type="button"
                class="btn btn-secondary h-10 px-3 text-xs"
                :disabled="generating || preparingSource"
                :title="t('onlineImage.novelai.source.useDisplayedForInpaint')"
                data-testid="use-displayed-for-inpaint"
                @click="reuseDisplayedImage('inpaint')"
              >
                <Icon name="edit" size="sm" />
                <span>{{ t('onlineImage.novelai.source.useDisplayedForInpaint') }}</span>
              </button>
              <button type="button" class="btn btn-secondary h-10 w-10 shrink-0 p-0" :title="t('onlineImage.download')" :aria-label="t('onlineImage.download')" @click="downloadHistory(selectedHistory)"><Icon name="download" size="sm" /></button>
            </div>
          </div>

          <div class="relative flex min-h-[520px] items-center justify-center overflow-hidden border-y border-gray-200 bg-gray-50 dark:border-dark-700 dark:bg-dark-900">
            <img v-if="selectedHistory" :src="selectedHistory.objectURL" :alt="t('onlineImage.resultAlt', { index: 1 })" class="max-h-[76vh] min-h-0 w-full object-contain" />
            <div v-else class="text-center">
              <Icon name="sparkles" size="xl" class="mx-auto text-gray-300 dark:text-dark-600" />
              <p class="mt-3 text-sm text-gray-500 dark:text-dark-400">{{ t('onlineImage.emptyResults') }}</p>
            </div>
            <div v-if="generating" class="absolute inset-0 flex items-center justify-center bg-white/80 backdrop-blur-sm dark:bg-dark-900/80">
              <div class="text-center"><LoadingSpinner size="lg" /><p class="mt-3 text-sm font-medium text-gray-700 dark:text-gray-200">{{ t('onlineImage.generating') }}</p></div>
            </div>
          </div>

          <div v-if="selectedHistory" class="mt-3 flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-gray-500 dark:text-dark-400">
            <span>{{ platformLabel(selectedHistory.platform) }}</span>
            <span>{{ selectedHistory.groupName }}</span>
            <span v-if="selectedHistory.generationMode">{{ historyModeLabel(selectedHistory.generationMode) }}</span>
            <span v-if="selectedHistory.referenceCount">{{ t('onlineImage.novelai.references.historyCount', { count: selectedHistory.referenceCount }) }}</span>
            <span v-if="selectedHistory.width && selectedHistory.height" class="tabular-nums">{{ selectedHistory.width }} × {{ selectedHistory.height }}</span>
            <span v-if="selectedHistory.estimatedCost !== null" class="tabular-nums">≈ ${{ formatCost(selectedHistory.estimatedCost) }}</span>
          </div>
        </section>

        <aside class="min-w-0 xl:border-l xl:border-gray-200 xl:pl-5 xl:dark:border-dark-700" data-testid="online-image-history">
          <div class="flex min-h-10 items-center justify-between gap-3">
            <div class="flex items-baseline gap-2">
              <h3 class="text-sm font-semibold text-gray-900 dark:text-white">{{ t('onlineImage.history.title') }}</h3>
              <span class="text-xs tabular-nums text-gray-500 dark:text-dark-400">{{ history.length }}</span>
            </div>
            <div class="flex gap-1">
              <button type="button" class="btn btn-secondary h-9 w-9 p-0" :disabled="history.length === 0 || exporting" :title="t('onlineImage.history.exportZip')" :aria-label="t('onlineImage.history.exportZip')" data-testid="export-history" @click="exportHistory"><Icon name="download" size="sm" /></button>
              <button type="button" class="btn btn-secondary h-9 w-9 p-0 text-red-600" :disabled="history.length === 0" :title="t('onlineImage.history.clear')" :aria-label="t('onlineImage.history.clear')" data-testid="clear-history" @click="clearHistory"><Icon name="trash" size="sm" /></button>
            </div>
          </div>

          <div v-if="generationError" class="mt-3 border border-red-200 bg-red-50 px-3 py-2.5 text-sm text-red-700 dark:border-red-900/60 dark:bg-red-950/30 dark:text-red-300" role="alert" data-testid="generation-error">
            {{ generationError }}
          </div>

          <div class="mt-3 max-h-[calc(100vh-190px)] space-y-2 overflow-y-auto p-1">
            <div
              v-for="item in history"
              :key="item.id"
              class="card flex w-full min-w-0 items-start gap-3 p-2 text-left transition-colors"
              :class="selectedHistoryId === item.id ? 'border-primary-500 ring-1 ring-primary-500' : 'hover:border-gray-300 dark:hover:border-dark-500'"
              :data-testid="`history-${item.id}`"
              role="button"
              tabindex="0"
              @click="selectedHistoryId = item.id"
              @keydown.enter.prevent="selectedHistoryId = item.id"
              @keydown.space.prevent="selectedHistoryId = item.id"
            >
              <img :src="item.objectURL" alt="" class="h-16 w-16 shrink-0 rounded object-cover" loading="lazy" />
              <span class="min-w-0 flex-1 py-0.5">
                <span class="block truncate text-xs font-semibold text-gray-800 dark:text-gray-200">{{ item.model }}</span>
                <span class="mt-1 block truncate text-xs text-gray-500 dark:text-dark-400">{{ item.prompt }}</span>
                <span v-if="item.generationMode" class="mt-1 block text-[11px] text-gray-500 dark:text-dark-400">{{ historyModeLabel(item.generationMode) }}</span>
                <span class="mt-1 block text-[11px] tabular-nums text-gray-400 dark:text-dark-500">{{ formatHistoryTime(item.createdAt) }}</span>
              </span>
              <button
                type="button"
                class="btn btn-secondary h-8 w-8 shrink-0 p-0 text-red-600"
                :title="t('onlineImage.history.delete')"
                :aria-label="t('onlineImage.history.delete')"
                :data-testid="`delete-history-${item.id}`"
                @click.stop="deleteHistory(item.id)"
              ><Icon name="trash" size="sm" /></button>
            </div>
          </div>
        </aside>
      </div>

      <GrokPromptAssistantDialog
        :show="grokPromptAssistantOpen"
        :source-image="grokPromptSourceImage"
        :references="supportsPreciseReferences ? preciseReferences : []"
        @close="grokPromptAssistantOpen = false"
        @apply="applyGrokPrompt"
      />
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import JSZip from 'jszip'
import { saveAs } from 'file-saver'
import { onlineImagesAPI } from '@/api/onlineImages'
import type { GeneratedNovelAIPrompt, GrokPromptSourceImage } from '@/api/grokPromptAssistant'
import type { NovelAICharacterGender, NovelAIImageAction, OnlineImageCostEstimate, OnlineImageGenerationRequest, OnlineImageGenerationResponse, OnlineImageModel, OnlineImagePlatform, OnlineImageResult, OnlineImageTask } from '@/api/onlineImages'
import AppLayout from '@/components/layout/AppLayout.vue'
import Icon from '@/components/icons/Icon.vue'
import Input from '@/components/common/Input.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'
import PlatformIcon from '@/components/common/PlatformIcon.vue'
import Select, { type SelectOption } from '@/components/common/Select.vue'
import TextArea from '@/components/common/TextArea.vue'
import Toggle from '@/components/common/Toggle.vue'
import GrokPromptAssistantDialog from '@/components/online-image/GrokPromptAssistantDialog.vue'
import NovelAIImageModePanel, { type NovelAIGenerationMode } from '@/components/online-image/NovelAIImageModePanel.vue'
import NovelAIReferenceStrip from '@/components/online-image/NovelAIReferenceStrip.vue'
import { readNovelAIImageBlob, type NovelAIImageAsset, type NovelAIPreciseReferenceAsset } from '@/utils/novelAIImageInputs'
import { clearOnlineImageHistory, deleteOnlineImageHistory, listOnlineImageHistory, saveOnlineImageHistory, type OnlineImageHistoryRecord } from '@/utils/onlineImageHistory'

type ModelOption = SelectOption & { platform: OnlineImagePlatform; model: string; groupName: string; legacy: boolean }
type NovelAICharacterForm = { id: number; gender: NovelAICharacterGender; prompt: string; negativePrompt: string }
type DimensionPreset = 'portrait' | 'landscape' | 'square' | 'custom'
type DisplayHistoryRecord = OnlineImageHistoryRecord & { objectURL: string }
type NovelAIImageModePanelExposed = { openMaskEditor: () => void }

const maxNovelAICharacters = 6
const maxImageEdge = 2048
const maxImagePixels = 2048 * 1536
const highStyleReferenceStrength = 0.7
const preferredDefaultModels = [
  ['novelai', 'nai-diffusion-4-5-curated'],
  ['novelai', 'nai-diffusion-4-5-full'],
  ['openai', 'gpt-image-2'],
  ['grok', 'grok-imagine'],
] as const
const pollIntervalMs = 1500
let nextCharacterID = 1
let estimateTimer: ReturnType<typeof setTimeout> | null = null
let estimateSequence = 0
let stopped = false

const { t } = useI18n()
const models = ref<OnlineImageModel[]>([])
const modelsLoading = ref(true)
const modelsError = ref('')
const selectedModelKey = ref<string | number | boolean | null>('')
const prompt = ref('')
const count = ref<number | string>(1)
const generating = ref(false)
const generationError = ref('')
const estimate = ref<OnlineImageCostEstimate | null>(null)
const estimateLoading = ref(false)
const dimensionPreset = ref<DimensionPreset>('portrait')
const generationMode = ref<NovelAIGenerationMode>('text-to-image')
const sourceImage = ref<NovelAIImageAsset | null>(null)
const modePanelRef = ref<NovelAIImageModePanelExposed | null>(null)
const maskDataURL = ref('')
const imageToImageStrength = ref(0.7)
const imageToImageNoise = ref<number | string>(0)
const inpaintStrength = ref<number | string>(1)
const preciseReferences = ref<NovelAIPreciseReferenceAsset[]>([])
const grokPromptAssistantOpen = ref(false)
const history = ref<DisplayHistoryRecord[]>([])
const selectedHistoryId = ref('')
const exporting = ref(false)
const preparingSource = ref(false)

const openAI = reactive({ size: 'auto', quality: 'auto', background: 'auto', outputFormat: 'png' })
const novelAI = reactive({
  width: 832 as number | string,
  height: 1216 as number | string,
  sampler: 'k_euler_ancestral',
  steps: 23 as number | string,
  cfgScale: 5 as number | string,
  cfgRescale: 0 as number | string,
  seed: '' as number | string,
  noiseSchedule: 'karras',
  negativePrompt: '',
  qualityTags: true,
  smea: false,
  smeaDyn: false,
  ucPreset: 0,
  characters: [] as NovelAICharacterForm[],
})

const dimensionPresets = computed(() => [
  { value: 'portrait' as const, label: t('onlineImage.novelai.presets.portrait'), width: 832, height: 1216 },
  { value: 'landscape' as const, label: t('onlineImage.novelai.presets.landscape'), width: 1216, height: 832 },
  { value: 'square' as const, label: t('onlineImage.novelai.presets.square'), width: 1024, height: 1024 },
  { value: 'custom' as const, label: t('onlineImage.novelai.presets.custom'), width: 0, height: 0 },
])
const modelKey = (model: OnlineImageModel) => `${model.group_id}::${model.model}`
const onlineImageSessionID = createOnlineImageSessionID()
const orderedModels = computed(() => orderNovelAIModels(models.value))
const selectedModel = computed(() => models.value.find(model => modelKey(model) === String(selectedModelKey.value)) || null)
const selectedHistory = computed(() => history.value.find(item => item.id === selectedHistoryId.value) || history.value[0] || null)
const availableNovelAIModels = computed(() => models.value.filter(model => model.platform === 'novelai'))
const canReuseDisplayedImage = computed(() => Boolean(selectedHistory.value && availableNovelAIModels.value.length))
const isOpenAI = computed(() => selectedModel.value?.platform === 'openai')
const isNovelAI = computed(() => selectedModel.value?.platform === 'novelai')
const supportsCharacters = computed(() => isNovelAI.value && selectedModel.value?.model.toLowerCase().startsWith('nai-diffusion-4'))
const supportsPreciseReferences = computed(() => isNovelAI.value && selectedModel.value?.model.toLowerCase().startsWith('nai-diffusion-4-5-'))
const grokPromptSourceImage = computed<GrokPromptSourceImage | null>(() => {
  const mode = generationMode.value
  if (!sourceImage.value || mode === 'text-to-image') return null
  return { dataURL: sourceImage.value.dataURL, mode }
})
const highStrengthStyleInpaintReferences = computed(() => {
  if (!supportsPreciseReferences.value || generationMode.value !== 'inpaint') return []
  return preciseReferences.value.filter(reference => (
    (reference.description === 'style' || reference.description === 'character&style')
    && boundedNumber(reference.strength, 0, 1) > highStyleReferenceStrength
  ))
})
const modelOptions = computed<ModelOption[]>(() => orderedModels.value.map(model => {
  const legacy = isLegacyNovelAIModel(model)
  const label = `${platformLabel(model.platform)} · ${model.model} · ${model.group_name}`
  return { value: modelKey(model), label: legacy ? `${label} · ${t('onlineImage.novelai.legacyBadge')}` : label, platform: model.platform, model: model.model, groupName: model.group_name, legacy }
}))
const dimensionError = computed(() => {
  if (!isNovelAI.value || generationMode.value === 'inpaint') return ''
  const rawWidth = Number(novelAI.width)
  const rawHeight = Number(novelAI.height)
  if (rawWidth > maxImageEdge || rawHeight > maxImageEdge) return t('onlineImage.novelai.edgeLimit', { max: maxImageEdge })
  if (Number.isFinite(rawWidth) && Number.isFinite(rawHeight) && rawWidth * rawHeight > maxImagePixels) return t('onlineImage.novelai.pixelLimit', { max: maxImagePixels.toLocaleString() })
  const width = multipleOf64(novelAI.width)
  const height = multipleOf64(novelAI.height)
  if (width > maxImageEdge || height > maxImageEdge) return t('onlineImage.novelai.edgeLimit', { max: maxImageEdge })
  if (width * height > maxImagePixels) return t('onlineImage.novelai.pixelLimit', { max: maxImagePixels.toLocaleString() })
  return ''
})
const inpaintSourceDimensionError = computed(() => {
  if (!isNovelAI.value || generationMode.value !== 'inpaint' || !sourceImage.value) return ''
  const { width, height } = sourceImage.value
  if (!Number.isInteger(width) || !Number.isInteger(height) || width < 64 || height < 64 || width % 64 !== 0 || height % 64 !== 0) {
    return t('onlineImage.novelai.inpaint.sourceDimensionsInvalid')
  }
  if (width > maxImageEdge || height > maxImageEdge) return t('onlineImage.novelai.edgeLimit', { max: maxImageEdge })
  if (width * height > maxImagePixels) return t('onlineImage.novelai.pixelLimit', { max: maxImagePixels.toLocaleString() })
  return ''
})
const generateButtonLabel = computed(() => {
  if (generating.value) return t('onlineImage.generating')
  if (estimateLoading.value) return `${t('onlineImage.generate')} · ${t('onlineImage.estimate.loading')}`
  if (!estimate.value) return t('onlineImage.generate')
  const prefix = estimate.value.conservative ? t('onlineImage.estimate.upTo') : t('onlineImage.estimate.approximately')
  return `${t('onlineImage.generate')} · ${prefix} $${formatCost(estimate.value.estimated_cost)}`
})
const generationInputError = computed(() => {
  if (!isNovelAI.value || generationMode.value === 'text-to-image') return ''
  if (!sourceImage.value) return t('onlineImage.novelai.source.required')
  if (inpaintSourceDimensionError.value) return inpaintSourceDimensionError.value
  if (generationMode.value === 'inpaint' && !maskDataURL.value) return t('onlineImage.novelai.inpaint.maskRequired')
  return ''
})

const openAISizeOptions = [{ value: 'auto', label: 'Auto' }, { value: '1024x1024', label: '1024 × 1024' }, { value: '1536x1024', label: '1536 × 1024' }, { value: '1024x1536', label: '1024 × 1536' }]
const qualityOptions = [{ value: 'auto', label: 'Auto' }, { value: 'low', label: 'Low' }, { value: 'medium', label: 'Medium' }, { value: 'high', label: 'High' }]
const backgroundOptions = computed(() => [{ value: 'auto', label: t('onlineImage.formats.auto') }, { value: 'opaque', label: t('onlineImage.formats.opaque') }, { value: 'transparent', label: t('onlineImage.formats.transparent') }])
const outputFormatOptions = [{ value: 'png', label: 'PNG' }, { value: 'jpeg', label: 'JPEG' }, { value: 'webp', label: 'WebP' }]
const samplerValues = [['k_euler_ancestral', 'eulerAncestral'], ['k_euler', 'euler'], ['k_dpmpp_2s_ancestral', 'dpmpp2sAncestral'], ['k_dpmpp_2m', 'dpmpp2m'], ['k_dpmpp_sde', 'dpmppSde'], ['ddim_v3', 'ddimV3']] as const
const noiseScheduleValues = [['karras', 'karras'], ['native', 'native'], ['exponential', 'exponential'], ['polyexponential', 'polyexponential']] as const
const samplerOptions = computed(() => samplerValues.map(([value, key]) => ({ value, label: t(`onlineImage.novelai.samplers.${key}.label`) })))
const noiseScheduleOptions = computed(() => noiseScheduleValues.map(([value, key]) => ({ value, label: t(`onlineImage.novelai.noiseSchedules.${key}.label`) })))
const samplerDescription = computed(() => { const option = samplerValues.find(([value]) => value === novelAI.sampler); return option ? t(`onlineImage.novelai.samplers.${option[1]}.description`) : '' })
const noiseScheduleDescription = computed(() => { const option = noiseScheduleValues.find(([value]) => value === novelAI.noiseSchedule); return option ? t(`onlineImage.novelai.noiseSchedules.${option[1]}.description`) : '' })
const ucPresetOptions = [0, 1, 2, 3, 4].map(value => ({ value, label: String(value) }))
const characterGenderOptions = computed(() => (['girl', 'boy', 'other'] as const).map(value => ({ value, label: t(`onlineImage.novelai.characters.genders.${value}`) })))

watch(() => novelAI.smea, enabled => { if (!enabled) novelAI.smeaDyn = false })
watch(() => JSON.stringify([
  selectedModelKey.value, prompt.value, count.value, openAI.size, openAI.quality,
  novelAI.width, novelAI.height, novelAI.steps, novelAI.smea, novelAI.smeaDyn,
  generationMode.value, sourceImage.value?.id || '', Boolean(maskDataURL.value), imageToImageStrength.value,
  imageToImageNoise.value, inpaintStrength.value,
  preciseReferences.value.map(reference => [reference.id, reference.description, reference.strength, reference.fidelity]),
]), scheduleEstimate)

function boundedInteger(value: number | string, minimum: number, maximum: number) { const parsed = Math.trunc(Number(value)); return Number.isFinite(parsed) ? Math.min(maximum, Math.max(minimum, parsed)) : minimum }
function boundedNumber(value: number | string, minimum: number, maximum: number) { const parsed = Number(value); return Number.isFinite(parsed) ? Math.min(maximum, Math.max(minimum, parsed)) : minimum }
function multipleOf64(value: number | string) { const parsed = Math.trunc(Number(value)); if (!Number.isFinite(parsed)) return 64; return Math.max(64, Math.round(parsed / 64) * 64) }
function platformLabel(platform: string) { return t(`onlineImage.platforms.${platform}`) }
function createOnlineImageSessionID() {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return `online-image-${crypto.randomUUID()}`
  return `online-image-${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
}
function formatCost(value: number) { return value < 0.01 ? value.toFixed(6) : value.toFixed(4) }
function formatHistoryTime(value: number) { return new Date(value).toLocaleString() }
function historyModeLabel(mode: NonNullable<OnlineImageHistoryRecord['generationMode']>) {
  const key = mode === 'text-to-image' ? 'textToImage' : mode === 'image-to-image' ? 'imageToImage' : 'inpaint'
  return t(`onlineImage.novelai.mode.${key}`)
}
function setSMEADyn(enabled: boolean) { novelAI.smeaDyn = novelAI.smea && enabled }
function applyGrokPrompt(result: GeneratedNovelAIPrompt) {
  prompt.value = result.positivePrompt
  novelAI.negativePrompt = result.negativePrompt
  novelAI.characters = result.characters.slice(0, maxNovelAICharacters).map(character => ({
    id: nextCharacterID++,
    gender: character.gender,
    prompt: character.prompt,
    negativePrompt: character.negativePrompt,
  }))
  generationError.value = ''
  scheduleEstimate()
}
function addCharacter() { if (novelAI.characters.length < maxNovelAICharacters) novelAI.characters.push({ id: nextCharacterID++, gender: 'girl', prompt: '', negativePrompt: '' }) }
function removeCharacter(index: number) { novelAI.characters.splice(index, 1) }
function applyDimensionPreset(value: DimensionPreset) { dimensionPreset.value = value; const preset = dimensionPresets.value.find(item => item.value === value); if (preset?.width) { novelAI.width = preset.width; novelAI.height = preset.height } }
function errorMessage(error: unknown, fallback: string) { if (typeof error === 'object' && error !== null && 'message' in error) { const message = String((error as { message?: unknown }).message || '').trim(); if (message) return message } return fallback }
function handleImageInputError(code: string) {
  const knownCodes = new Set(['unsupported_type', 'file_too_large', 'invalid_image', 'edge_too_large', 'pixels_too_large'])
  generationError.value = knownCodes.has(code) ? t(`onlineImage.novelai.inputs.${code}`) : t('onlineImage.novelai.inputs.invalid_image')
}

function novelAIModelRank(model: OnlineImageModel) {
  const name = model.model.toLowerCase()
  if (name === 'nai-diffusion-4-5-curated') return 0
  if (name === 'nai-diffusion-4-5-full') return 1
  if (name.startsWith('nai-diffusion-4-5-')) return 2
  if (name.includes('curated-preview')) return 10
  if (name === 'nai-diffusion-4-full') return 11
  if (name.startsWith('nai-diffusion-4-')) return 12
  if (name === 'nai-diffusion-3') return 20
  if (name === 'nai-diffusion-furry-3') return 21
  if (name.includes('diffusion-3')) return 22
  return 99
}

function orderNovelAIModels(available: OnlineImageModel[]) {
  const novelAI = available
    .filter(model => model.platform === 'novelai')
    .map((model, index) => ({ model, index }))
    .sort((left, right) => novelAIModelRank(left.model) - novelAIModelRank(right.model) || left.index - right.index)
    .map(item => item.model)
  let novelAIIndex = 0
  return available.map(model => model.platform === 'novelai' ? novelAI[novelAIIndex++] : model)
}

function isLegacyNovelAIModel(model: OnlineImageModel) {
  if (model.platform !== 'novelai') return false
  const name = model.model.toLowerCase()
  if (name.startsWith('nai-diffusion-4-5-')) return false
  return name.startsWith('nai-diffusion-4-') || name === 'nai-diffusion-3' || name === 'nai-diffusion-furry-3' || name.includes('diffusion-3')
}

function preferredDefaultModel(available: OnlineImageModel[]) {
  for (const [platform, name] of preferredDefaultModels) {
    const match = available.find(model => model.platform === platform && model.model.toLowerCase() === name)
    if (match) return match
  }
  return available[0] || null
}

function preferredNovelAIModel(item: DisplayHistoryRecord): OnlineImageModel | null {
  if (selectedModel.value?.platform === 'novelai') return selectedModel.value
  return availableNovelAIModels.value.find(model => model.model === item.model && model.group_name === item.groupName)
    || availableNovelAIModels.value.find(model => model.model === item.model)
    || availableNovelAIModels.value[0]
    || null
}

function fitSourceCanvas(width: number, height: number) {
  const scale = Math.min(1, maxImageEdge / width, maxImageEdge / height, Math.sqrt(maxImagePixels / (width * height)))
  let fittedWidth = Math.max(64, Math.floor(width * scale / 64) * 64)
  let fittedHeight = Math.max(64, Math.floor(height * scale / 64) * 64)
  while (fittedWidth * fittedHeight > maxImagePixels) {
    if (fittedWidth >= fittedHeight && fittedWidth > 64) fittedWidth -= 64
    else if (fittedHeight > 64) fittedHeight -= 64
    else break
  }
  novelAI.width = fittedWidth
  novelAI.height = fittedHeight
  const preset = dimensionPresets.value.find(item => item.width === fittedWidth && item.height === fittedHeight)
  dimensionPreset.value = preset?.value || 'custom'
}

async function reuseDisplayedImage(mode: Exclude<NovelAIGenerationMode, 'text-to-image'>) {
  const item = selectedHistory.value
  if (!item || preparingSource.value) return
  const targetModel = preferredNovelAIModel(item)
  if (!targetModel) return
  preparingSource.value = true
  generationError.value = ''
  try {
    const asset = await readNovelAIImageBlob(item.blob, historyFilename(item), { width: item.width, height: item.height })
    selectedModelKey.value = modelKey(targetModel)
    generationMode.value = mode
    sourceImage.value = asset
    maskDataURL.value = ''
    if (mode === 'image-to-image') fitSourceCanvas(asset.width, asset.height)
    onModelChange()
    await nextTick()
    if (mode === 'inpaint') modePanelRef.value?.openMaskEditor()
  } catch (error) {
    handleImageInputError(error instanceof Error ? error.message : 'invalid_image')
  } finally {
    preparingSource.value = false
  }
}

async function loadModels() {
  modelsLoading.value = true
  modelsError.value = ''
  try {
    const available = await onlineImagesAPI.listModels()
    models.value = available
    if (!available.some(model => modelKey(model) === String(selectedModelKey.value))) {
      const preferred = preferredDefaultModel(available)
      selectedModelKey.value = preferred ? modelKey(preferred) : ''
    }
  } catch (error) {
    modelsError.value = errorMessage(error, t('onlineImage.loadModelsFailed'))
  } finally {
    modelsLoading.value = false
  }
}

function onModelChange() { generationError.value = ''; estimate.value = null; scheduleEstimate() }

function generationPayload(model: OnlineImageModel): OnlineImageGenerationRequest {
  const payload: OnlineImageGenerationRequest = { group_id: model.group_id, model: model.model, prompt: prompt.value.trim(), online_image_session_id: onlineImageSessionID, n: boundedInteger(count.value, 1, model.platform === 'novelai' ? 8 : 4), response_format: 'b64_json' }
  if (model.platform === 'novelai') {
    const action: NovelAIImageAction = generationMode.value === 'image-to-image' ? 'img2img' : generationMode.value === 'inpaint' ? 'infill' : 'generate'
    const width = action === 'infill' && sourceImage.value ? sourceImage.value.width : multipleOf64(novelAI.width)
    const height = action === 'infill' && sourceImage.value ? sourceImage.value.height : multipleOf64(novelAI.height)
    if (width > maxImageEdge || height > maxImageEdge || width * height > maxImagePixels) throw new Error(dimensionError.value)
    if (action !== 'infill') {
      novelAI.width = width
      novelAI.height = height
    }
    payload.size = `${width}x${height}`
    payload.novelai = { action, negative_prompt: novelAI.negativePrompt.trim() || undefined, steps: boundedInteger(novelAI.steps, 1, 50), sampler: novelAI.sampler, cfg_scale: boundedNumber(novelAI.cfgScale, 0, 20), cfg_rescale: boundedNumber(novelAI.cfgRescale, 0, 1), noise_schedule: novelAI.noiseSchedule, smea: novelAI.smea, smea_dyn: novelAI.smeaDyn, quality_tags: novelAI.qualityTags, uc_preset: novelAI.ucPreset }
    if (action === 'img2img' && sourceImage.value) {
      payload.novelai.image = sourceImage.value.dataURL
      payload.novelai.strength = boundedNumber(imageToImageStrength.value, 0, 1)
      payload.novelai.noise = boundedNumber(imageToImageNoise.value, 0, 1)
    }
    if (action === 'infill' && sourceImage.value && maskDataURL.value) {
      payload.novelai.image = sourceImage.value.dataURL
      payload.novelai.mask = maskDataURL.value
      payload.novelai.inpaint_img2img_strength = boundedNumber(inpaintStrength.value, 0, 1)
    }
    if (supportsPreciseReferences.value && preciseReferences.value.length) {
      payload.novelai.references = preciseReferences.value.map(reference => ({
        image: reference.dataURL,
        description: reference.description,
        strength: boundedNumber(reference.strength, 0, 1),
        fidelity: boundedNumber(reference.fidelity, 0, 1),
        information_extracted: boundedNumber(reference.informationExtracted, 0, 1),
      }))
    }
    if (supportsCharacters.value && novelAI.characters.length) payload.novelai.characters = novelAI.characters.map(character => ({ gender: character.gender, prompt: character.prompt.trim() || undefined, negative_prompt: character.negativePrompt.trim() || undefined }))
    if (String(novelAI.seed).trim()) payload.novelai.seed = boundedInteger(novelAI.seed, 0, 4294967295)
  } else if (model.platform === 'openai') {
    payload.size = openAI.size
    if (openAI.quality !== 'auto') payload.quality = openAI.quality
    payload.background = openAI.background as OnlineImageGenerationRequest['background']
    payload.output_format = openAI.outputFormat as OnlineImageGenerationRequest['output_format']
  }
  return payload
}

function scheduleEstimate() {
  if (estimateTimer) clearTimeout(estimateTimer)
  estimate.value = null
  estimateLoading.value = false
  const sequence = ++estimateSequence
  if (!selectedModel.value || dimensionError.value || generationInputError.value) return
  estimateTimer = setTimeout(() => loadEstimate(sequence), 350)
}

async function loadEstimate(sequence = ++estimateSequence) {
  if (estimateTimer) {
    clearTimeout(estimateTimer)
    estimateTimer = null
  }
  const model = selectedModel.value
  if (!model || dimensionError.value || generationInputError.value || stopped) return
  estimateLoading.value = true
  try {
    const result = await onlineImagesAPI.estimate(generationPayload(model))
    if (sequence === estimateSequence) estimate.value = result
  } catch {
    if (sequence === estimateSequence) estimate.value = null
  } finally {
    if (sequence === estimateSequence) estimateLoading.value = false
  }
}

async function generate() {
  const model = selectedModel.value
  if (!model) { generationError.value = t('onlineImage.selectModel'); return }
  if (!prompt.value.trim()) { generationError.value = t('onlineImage.promptRequired'); return }
  if (generationInputError.value) { generationError.value = generationInputError.value; return }
  generationError.value = ''
  generating.value = true
  try {
    const payload = generationPayload(model)
    count.value = payload.n || 1
    if (!estimate.value) await loadEstimate()
    const submitted = await onlineImagesAPI.generate(payload)
    const task = await pollTask(submitted.task_id)
    if (task.status === 'failed') throw new Error(taskErrorMessage(task))
    if (!task.result) throw new Error(t('onlineImage.emptyResponse'))
    await persistResults(task.result, task.task_id, model, payload, estimate.value)
  } catch (error) {
    generationError.value = errorMessage(error, t('onlineImage.generationFailed'))
  } finally {
    generating.value = false
  }
}

async function pollTask(taskId: string): Promise<OnlineImageTask> {
  while (!stopped) {
    const task = await onlineImagesAPI.getTask(taskId)
    if (task.status !== 'processing') return task
    await new Promise(resolve => setTimeout(resolve, pollIntervalMs))
  }
  throw new Error(t('onlineImage.generationCancelled'))
}

function taskErrorMessage(task: OnlineImageTask) {
  if (typeof task.error === 'string') return task.error
  return task.error?.message || t('onlineImage.generationFailed')
}

async function persistResults(response: OnlineImageGenerationResponse, taskId: string, model: OnlineImageModel, payload: OnlineImageGenerationRequest, cost: OnlineImageCostEstimate | null) {
  const usable = Array.isArray(response.data) ? response.data.filter(item => Boolean(item.b64_json || safeRemoteURL(item.url))) : []
  if (!usable.length) throw new Error(t('onlineImage.emptyResponse'))
  const createdAt = Date.now()
  const ids: string[] = []
  for (let index = 0; index < usable.length; index += 1) {
    const item = usable[index]
    const mimeType = resultMimeType(model.platform)
    const blob = await resultBlob(item, mimeType)
    const [width, height] = requestDimensions(payload.size)
    const id = `${taskId}-${index}-${createdAt}`
    ids.push(id)
    await saveOnlineImageHistory({ id, taskId, createdAt: createdAt + index, model: model.model, platform: model.platform, groupName: model.group_name, prompt: payload.prompt, width, height, mimeType: blob.type || mimeType, extension: resultExtension(model.platform), estimatedCost: cost?.estimated_cost ?? null, revisedPrompt: item.revised_prompt || '', generationMode: historyGenerationMode(model, payload), referenceCount: model.platform === 'novelai' ? payload.novelai?.references?.length || 0 : 0, blob })
  }
  await loadHistory(ids[0])
}

function historyGenerationMode(model: OnlineImageModel, payload: OnlineImageGenerationRequest): NonNullable<OnlineImageHistoryRecord['generationMode']> {
  if (model.platform !== 'novelai') return 'text-to-image'
  if (payload.novelai?.action === 'img2img') return 'image-to-image'
  if (payload.novelai?.action === 'infill') return 'inpaint'
  return 'text-to-image'
}

function resultMimeType(platform: string) { if (platform === 'novelai') return 'image/png'; if (openAI.outputFormat === 'jpeg') return 'image/jpeg'; if (openAI.outputFormat === 'webp') return 'image/webp'; return 'image/png' }
function resultExtension(platform: string) { if (platform === 'novelai') return 'png'; return openAI.outputFormat === 'jpeg' ? 'jpg' : openAI.outputFormat }
function requestDimensions(size?: string): [number | null, number | null] { const match = String(size || '').match(/^(\d+)x(\d+)$/i); return match ? [Number(match[1]), Number(match[2])] : [null, null] }
function safeRemoteURL(value?: string) { if (!value) return ''; try { const parsed = new URL(value); return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.toString() : '' } catch { return '' } }

async function resultBlob(result: OnlineImageResult, mimeType: string): Promise<Blob> {
  if (result.b64_json) {
    const binary = atob(result.b64_json)
    const bytes = new Uint8Array(binary.length)
    for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index)
    return new Blob([bytes], { type: mimeType })
  }
  const url = safeRemoteURL(result.url)
  if (!url) throw new Error(t('onlineImage.emptyResponse'))
  const response = await fetch(url)
  if (!response.ok) throw new Error(t('onlineImage.history.storeFailed'))
  return response.blob()
}

function revokeHistoryURLs() { history.value.forEach(item => URL.revokeObjectURL(item.objectURL)) }
async function loadHistory(selectId = '') {
  const records = await listOnlineImageHistory()
  revokeHistoryURLs()
  history.value = records.map(record => ({ ...record, objectURL: URL.createObjectURL(record.blob) }))
  selectedHistoryId.value = selectId && history.value.some(item => item.id === selectId) ? selectId : (selectedHistoryId.value && history.value.some(item => item.id === selectedHistoryId.value) ? selectedHistoryId.value : history.value[0]?.id || '')
}

function historyFilename(item: OnlineImageHistoryRecord, index = 0) { const stamp = new Date(item.createdAt).toISOString().replace(/[:.]/g, '-'); return `${stamp}-${index + 1}-${item.model.replace(/[^a-zA-Z0-9._-]+/g, '_')}.${item.extension}` }
function downloadHistory(item: DisplayHistoryRecord) { saveAs(item.blob, historyFilename(item)) }

async function exportHistory() {
  exporting.value = true
  generationError.value = ''
  try {
    const zip = new JSZip()
    history.value.forEach((item, index) => zip.file(historyFilename(item, index), item.blob))
    zip.file('metadata.json', JSON.stringify(history.value.map(({ objectURL: _objectURL, blob: _blob, ...item }) => ({ ...item, size: _blob.size })), null, 2))
    saveAs(await zip.generateAsync({ type: 'blob', compression: 'DEFLATE', compressionOptions: { level: 6 } }), `online-images-${new Date().toISOString().slice(0, 10)}.zip`)
  } catch (error) { generationError.value = errorMessage(error, t('onlineImage.history.exportFailed')) } finally { exporting.value = false }
}

async function clearHistory() {
  if (!window.confirm(t('onlineImage.history.clearConfirm'))) return
  try { await clearOnlineImageHistory(); selectedHistoryId.value = ''; await loadHistory() } catch (error) { generationError.value = errorMessage(error, t('onlineImage.history.clearFailed')) }
}

async function deleteHistory(id: string) {
  if (!history.value.some(item => item.id === id)) return
  if (!window.confirm(t('onlineImage.history.deleteConfirm'))) return
  try {
    await deleteOnlineImageHistory(id)
    if (selectedHistoryId.value === id) selectedHistoryId.value = ''
    await loadHistory()
  } catch (error) { generationError.value = errorMessage(error, t('onlineImage.history.deleteFailed')) }
}

onMounted(async () => { await Promise.all([loadModels(), loadHistory()]); scheduleEstimate() })
onBeforeUnmount(() => { stopped = true; if (estimateTimer) clearTimeout(estimateTimer); revokeHistoryURLs() })
</script>
