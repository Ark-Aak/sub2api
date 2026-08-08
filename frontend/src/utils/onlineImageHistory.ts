export interface OnlineImageHistoryRecord {
  id: string
  taskId: string
  createdAt: number
  model: string
  platform: string
  groupName: string
  prompt: string
  width: number | null
  height: number | null
  mimeType: string
  extension: string
  estimatedCost: number | null
  revisedPrompt: string
  generationMode?: 'text-to-image' | 'image-to-image' | 'inpaint'
  referenceCount?: number
  blob: Blob
}

const databaseName = 'sub2api-online-images'
const storeName = 'history'
const databaseVersion = 1
let databasePromise: Promise<IDBDatabase | null> | null = null
const memoryFallback = new Map<string, OnlineImageHistoryRecord>()

function cloneRecord(record: OnlineImageHistoryRecord): OnlineImageHistoryRecord {
  return { ...record }
}

function openDatabase(): Promise<IDBDatabase | null> {
  if (databasePromise) return databasePromise
  if (typeof window === 'undefined' || !('indexedDB' in window)) {
    databasePromise = Promise.resolve(null)
    return databasePromise
  }
  databasePromise = new Promise(resolve => {
    const request = window.indexedDB.open(databaseName, databaseVersion)
    request.onupgradeneeded = () => {
      const database = request.result
      if (!database.objectStoreNames.contains(storeName)) {
        database.createObjectStore(storeName, { keyPath: 'id' })
      }
    }
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => resolve(null)
    request.onblocked = () => resolve(null)
  })
  return databasePromise
}

export async function saveOnlineImageHistory(record: OnlineImageHistoryRecord): Promise<void> {
  const database = await openDatabase()
  if (!database) {
    memoryFallback.set(record.id, cloneRecord(record))
    return
  }
  await new Promise<void>((resolve, reject) => {
    const transaction = database.transaction(storeName, 'readwrite')
    transaction.objectStore(storeName).put(record)
    transaction.oncomplete = () => resolve()
    transaction.onerror = () => reject(transaction.error || new Error('Failed to save image history'))
    transaction.onabort = () => reject(transaction.error || new Error('Failed to save image history'))
  })
}

export async function listOnlineImageHistory(): Promise<OnlineImageHistoryRecord[]> {
  const database = await openDatabase()
  if (!database) {
    return Array.from(memoryFallback.values()).map(cloneRecord).sort((a, b) => b.createdAt - a.createdAt)
  }
  const records = await new Promise<OnlineImageHistoryRecord[]>((resolve, reject) => {
    const transaction = database.transaction(storeName, 'readonly')
    const request = transaction.objectStore(storeName).getAll()
    request.onsuccess = () => resolve(request.result as OnlineImageHistoryRecord[])
    request.onerror = () => reject(request.error || new Error('Failed to load image history'))
  })
  return records.sort((a, b) => b.createdAt - a.createdAt)
}

export async function clearOnlineImageHistory(): Promise<void> {
  const database = await openDatabase()
  memoryFallback.clear()
  if (!database) return
  await new Promise<void>((resolve, reject) => {
    const transaction = database.transaction(storeName, 'readwrite')
    transaction.objectStore(storeName).clear()
    transaction.oncomplete = () => resolve()
    transaction.onerror = () => reject(transaction.error || new Error('Failed to clear image history'))
    transaction.onabort = () => reject(transaction.error || new Error('Failed to clear image history'))
  })
}

export async function deleteOnlineImageHistory(id: string): Promise<void> {
  const database = await openDatabase()
  memoryFallback.delete(id)
  if (!database) return
  await new Promise<void>((resolve, reject) => {
    const transaction = database.transaction(storeName, 'readwrite')
    transaction.objectStore(storeName).delete(id)
    transaction.oncomplete = () => resolve()
    transaction.onerror = () => reject(transaction.error || new Error('Failed to delete image history'))
    transaction.onabort = () => reject(transaction.error || new Error('Failed to delete image history'))
  })
}
