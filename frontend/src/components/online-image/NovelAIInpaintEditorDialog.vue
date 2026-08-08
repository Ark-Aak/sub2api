<template>
  <BaseDialog
    :show="show"
    :title="t('onlineImage.novelai.inpaint.editorTitle')"
    width="extra-wide"
    :close-on-escape="!drawing"
    @close="emit('close')"
  >
    <div v-if="source" class="grid gap-5 lg:grid-cols-[minmax(0,1fr)_220px]">
      <div class="flex min-h-[320px] items-center justify-center overflow-auto bg-gray-100 p-2 dark:bg-dark-900">
        <div class="relative w-full overflow-hidden" :style="canvasFrameStyle">
          <img :src="source.dataURL" alt="" class="absolute inset-0 h-full w-full select-none object-fill" draggable="false" />
          <canvas
            ref="maskCanvas"
            class="absolute inset-0 h-full w-full touch-none cursor-crosshair"
            :width="source.width"
            :height="source.height"
            data-testid="inpaint-mask-canvas"
            @pointerdown="startStroke"
            @pointermove="continueStroke"
            @pointerup="finishStroke"
            @pointercancel="finishStroke"
          />
        </div>
      </div>

      <div class="space-y-5">
        <div class="grid grid-cols-2 gap-2" role="group" :aria-label="t('onlineImage.novelai.inpaint.tool')">
          <button
            type="button"
            class="btn px-3 py-2"
            :class="tool === 'brush' ? 'btn-primary' : 'btn-secondary'"
            :aria-pressed="tool === 'brush'"
            data-testid="inpaint-brush"
            @click="tool = 'brush'"
          >
            <Icon name="edit" size="sm" />
            <span>{{ t('onlineImage.novelai.inpaint.brush') }}</span>
          </button>
          <button
            type="button"
            class="btn px-3 py-2"
            :class="tool === 'eraser' ? 'btn-primary' : 'btn-secondary'"
            :aria-pressed="tool === 'eraser'"
            data-testid="inpaint-eraser"
            @click="tool = 'eraser'"
          >
            <Icon name="eraser" size="sm" />
            <span>{{ t('onlineImage.novelai.inpaint.eraser') }}</span>
          </button>
        </div>

        <div>
          <div class="mb-2 flex items-center justify-between gap-3">
            <label class="input-label mb-0" for="inpaint-brush-size">{{ t('onlineImage.novelai.inpaint.brushSize') }}</label>
            <span class="text-sm font-semibold tabular-nums text-gray-800 dark:text-gray-200">{{ brushSize }}</span>
          </div>
          <input id="inpaint-brush-size" v-model.number="brushSize" type="range" min="4" max="256" step="4" class="h-2 w-full cursor-pointer accent-primary-600" />
        </div>

        <div class="grid grid-cols-2 gap-2 border-y border-gray-200 py-4 dark:border-dark-700">
          <button type="button" class="btn btn-secondary px-3 py-2" :disabled="undoStack.length === 0" data-testid="inpaint-undo" @click="undo">
            <Icon name="undo" size="sm" />
            <span>{{ t('onlineImage.novelai.inpaint.undo') }}</span>
          </button>
          <button type="button" class="btn btn-secondary px-3 py-2" @click="clearMask">{{ t('onlineImage.novelai.inpaint.clear') }}</button>
          <button type="button" class="btn btn-secondary col-span-2 px-3 py-2" @click="invertMask">{{ t('onlineImage.novelai.inpaint.invert') }}</button>
        </div>

        <div class="flex items-center gap-2 text-xs text-gray-500 dark:text-dark-400">
          <span class="h-3 w-3 rounded-full border border-gray-300 bg-white dark:border-dark-600"></span>
          <span>{{ t('onlineImage.novelai.inpaint.maskedArea') }}</span>
        </div>
      </div>
    </div>

    <template #footer>
      <button type="button" class="btn btn-secondary" @click="emit('close')">{{ t('common.cancel') }}</button>
      <button type="button" class="btn btn-primary" :disabled="!source" data-testid="save-inpaint-mask" @click="saveMask">
        <Icon name="check" size="sm" />
        <span>{{ t('onlineImage.novelai.inpaint.done') }}</span>
      </button>
    </template>
  </BaseDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BaseDialog from '@/components/common/BaseDialog.vue'
import Icon from '@/components/icons/Icon.vue'
import type { NovelAIImageAsset } from '@/utils/novelAIImageInputs'

const props = defineProps<{
  show: boolean
  source: NovelAIImageAsset | null
  maskDataUrl: string
}>()

const emit = defineEmits<{
  close: []
  save: [maskDataURL: string]
}>()

const { t } = useI18n()
const maskCanvas = ref<HTMLCanvasElement | null>(null)
const tool = ref<'brush' | 'eraser'>('brush')
const brushSize = ref(64)
const drawing = ref(false)
const lastPoint = ref<{ x: number; y: number } | null>(null)
const undoStack = ref<string[]>([])
const canvasFrameStyle = computed(() => ({
  aspectRatio: props.source ? `${props.source.width} / ${props.source.height}` : '1 / 1',
  maxWidth: props.source ? `min(100%, ${Math.max(30, 62 * props.source.width / props.source.height)}vh)` : '100%',
}))

watch(() => [props.show, props.source?.id, props.maskDataUrl] as const, async ([show]) => {
  if (!show || !props.source) return
  await nextTick()
  await initializeMask()
}, { immediate: true })

async function initializeMask() {
  const canvas = maskCanvas.value
  if (!canvas || !props.source) return
  canvas.width = props.source.width
  canvas.height = props.source.height
  const context = canvas.getContext('2d', { willReadFrequently: true })
  if (!context) return
  context.clearRect(0, 0, canvas.width, canvas.height)
  undoStack.value = []
  if (!props.maskDataUrl) return
  const image = await loadImage(props.maskDataUrl)
  const scratch = document.createElement('canvas')
  scratch.width = canvas.width
  scratch.height = canvas.height
  const scratchContext = scratch.getContext('2d', { willReadFrequently: true })
  if (!scratchContext) return
  scratchContext.drawImage(image, 0, 0, scratch.width, scratch.height)
  const pixels = scratchContext.getImageData(0, 0, scratch.width, scratch.height)
  for (let index = 0; index < pixels.data.length; index += 4) {
    const intensity = Math.max(pixels.data[index], pixels.data[index + 1], pixels.data[index + 2])
    pixels.data[index] = 255
    pixels.data[index + 1] = 255
    pixels.data[index + 2] = 255
    pixels.data[index + 3] = intensity
  }
  context.putImageData(pixels, 0, 0)
}

function startStroke(event: PointerEvent) {
  const canvas = maskCanvas.value
  if (!canvas) return
  captureSnapshot()
  drawing.value = true
  canvas.setPointerCapture(event.pointerId)
  lastPoint.value = canvasPoint(event, canvas)
  drawSegment(lastPoint.value, lastPoint.value)
}

function continueStroke(event: PointerEvent) {
  if (!drawing.value || !lastPoint.value || !maskCanvas.value) return
  const nextPoint = canvasPoint(event, maskCanvas.value)
  drawSegment(lastPoint.value, nextPoint)
  lastPoint.value = nextPoint
}

function finishStroke(event: PointerEvent) {
  if (!drawing.value) return
  drawing.value = false
  lastPoint.value = null
  const canvas = maskCanvas.value
  if (canvas?.hasPointerCapture(event.pointerId)) canvas.releasePointerCapture(event.pointerId)
}

function drawSegment(from: { x: number; y: number } | null, to: { x: number; y: number } | null) {
  const canvas = maskCanvas.value
  const context = canvas?.getContext('2d')
  if (!canvas || !context || !from || !to) return
  context.save()
  context.globalCompositeOperation = tool.value === 'eraser' ? 'destination-out' : 'source-over'
  context.strokeStyle = '#ffffff'
  context.fillStyle = '#ffffff'
  context.lineWidth = brushSize.value
  context.lineCap = 'round'
  context.lineJoin = 'round'
  context.beginPath()
  context.moveTo(from.x, from.y)
  context.lineTo(to.x, to.y)
  context.stroke()
  if (from.x === to.x && from.y === to.y) {
    context.beginPath()
    context.arc(to.x, to.y, brushSize.value / 2, 0, Math.PI * 2)
    context.fill()
  }
  context.restore()
}

function canvasPoint(event: PointerEvent, canvas: HTMLCanvasElement) {
  const bounds = canvas.getBoundingClientRect()
  return {
    x: (event.clientX - bounds.left) * canvas.width / Math.max(1, bounds.width),
    y: (event.clientY - bounds.top) * canvas.height / Math.max(1, bounds.height),
  }
}

function captureSnapshot() {
  const canvas = maskCanvas.value
  if (!canvas) return
  undoStack.value = [...undoStack.value.slice(-9), canvas.toDataURL('image/png')]
}

async function undo() {
  const previous = undoStack.value.pop()
  const canvas = maskCanvas.value
  const context = canvas?.getContext('2d')
  if (!previous || !canvas || !context) return
  const image = await loadImage(previous)
  context.clearRect(0, 0, canvas.width, canvas.height)
  context.drawImage(image, 0, 0, canvas.width, canvas.height)
}

function clearMask() {
  const canvas = maskCanvas.value
  const context = canvas?.getContext('2d')
  if (!canvas || !context) return
  captureSnapshot()
  context.clearRect(0, 0, canvas.width, canvas.height)
}

function invertMask() {
  const canvas = maskCanvas.value
  const context = canvas?.getContext('2d', { willReadFrequently: true })
  if (!canvas || !context) return
  captureSnapshot()
  const pixels = context.getImageData(0, 0, canvas.width, canvas.height)
  for (let index = 0; index < pixels.data.length; index += 4) {
    pixels.data[index] = 255
    pixels.data[index + 1] = 255
    pixels.data[index + 2] = 255
    pixels.data[index + 3] = 255 - pixels.data[index + 3]
  }
  context.putImageData(pixels, 0, 0)
}

function saveMask() {
  const canvas = maskCanvas.value
  if (!canvas) return
  const output = document.createElement('canvas')
  output.width = canvas.width
  output.height = canvas.height
  const context = output.getContext('2d')
  if (!context) return
  context.fillStyle = '#000000'
  context.fillRect(0, 0, output.width, output.height)
  context.drawImage(canvas, 0, 0)
  emit('save', output.toDataURL('image/png'))
}

function loadImage(source: string): Promise<HTMLImageElement> {
  return new Promise((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve(image)
    image.onerror = () => reject(new Error('invalid_image'))
    image.src = source
  })
}
</script>
