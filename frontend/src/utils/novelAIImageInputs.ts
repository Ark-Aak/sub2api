import type { NovelAIPreciseReferenceDescription } from '@/api/onlineImages'

export const maxNovelAIInputBytes = 10 * 1024 * 1024
export const maxNovelAIInputEdge = 8192
export const maxNovelAIInputPixels = 16 * 1024 * 1024
export const maxNovelAIPreciseReferences = 5

const acceptedImageTypes = new Set(['image/png', 'image/jpeg', 'image/webp'])

export interface NovelAIImageAsset {
  id: string
  name: string
  dataURL: string
  width: number
  height: number
}

export interface NovelAIPreciseReferenceAsset extends NovelAIImageAsset {
  description: NovelAIPreciseReferenceDescription
  strength: number
  fidelity: number
  informationExtracted: number
}

export async function readNovelAIImageFile(file: File): Promise<NovelAIImageAsset> {
  return readNovelAIImageBlob(file, file.name)
}

export async function readNovelAIImageBlob(
  blob: Blob,
  name = 'image.png',
  knownDimensions?: { width: number | null; height: number | null },
): Promise<NovelAIImageAsset> {
  const mimeType = blob.type.toLowerCase().split(';', 1)[0]
  if (!acceptedImageTypes.has(mimeType)) throw new Error('unsupported_type')
  if (blob.size <= 0 || blob.size > maxNovelAIInputBytes) throw new Error('file_too_large')
  const dataURL = await readBlobAsDataURL(blob)
  const suppliedWidth = Number(knownDimensions?.width)
  const suppliedHeight = Number(knownDimensions?.height)
  const dimensions = suppliedWidth > 0 && suppliedHeight > 0
    ? { width: suppliedWidth, height: suppliedHeight }
    : await readImageDimensions(dataURL)
  const { width, height } = dimensions
  if (width <= 0 || height <= 0) throw new Error('invalid_image')
  if (width > maxNovelAIInputEdge || height > maxNovelAIInputEdge) throw new Error('edge_too_large')
  if (width * height > maxNovelAIInputPixels) throw new Error('pixels_too_large')
  return {
    id: createAssetID(),
    name: name || 'image.png',
    dataURL,
    width,
    height,
  }
}

function readBlobAsDataURL(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader()
    reader.onload = () => typeof reader.result === 'string' ? resolve(reader.result) : reject(new Error('invalid_image'))
    reader.onerror = () => reject(new Error('invalid_image'))
    reader.readAsDataURL(blob)
  })
}

function readImageDimensions(dataURL: string): Promise<{ width: number; height: number }> {
  return new Promise((resolve, reject) => {
    const image = new Image()
    image.onload = () => resolve({ width: image.naturalWidth, height: image.naturalHeight })
    image.onerror = () => reject(new Error('invalid_image'))
    image.src = dataURL
  })
}

function createAssetID(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') return crypto.randomUUID()
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2)}`
}
