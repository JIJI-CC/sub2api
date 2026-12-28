<template>
  <div v-if="normalizedEndpoint && normalizedSiteKey" class="cap-captcha-wrapper relative">
    <div
      v-if="loading"
      role="status"
      class="absolute inset-0 z-10 flex items-center justify-center rounded-lg border border-gray-200 bg-gray-50 text-sm text-gray-500 dark:border-dark-600 dark:bg-dark-700 dark:text-gray-400"
    >
      {{ t('auth.captchaLoading') }}
    </div>
    <button
      v-if="loadError && !loading"
      type="button"
      data-testid="cap-captcha-retry"
      class="cap-captcha-retry-btn"
      @click="retryInitialize"
    >
      {{ t('auth.turnstileFailed') }}
    </button>
    <div v-show="!loadError" ref="containerRef" class="cap-captcha-container"></div>
  </div>
</template>

<script lang="ts">
const WIDGET_READY_TIMEOUT_MS = 10_000

interface PendingScriptEntry {
  script: HTMLScriptElement
  promise: Promise<void>
}

// 模块级在途加载去重：避免 <script> 已触发 load 但 customElements.whenDefined('cap-widget')
// 尚未完成期间，二次挂载或 reset() 重复绑定一次性 load 监听器导致 Promise 永久挂起。
const pendingScriptLoads = new Map<string, PendingScriptEntry>()

declare global {
  interface Window {
    CAP_SCRIPT_NONCE?: string
    CAP_CUSTOM_WASM_URL?: string
    CAP_CUSTOM_HASHWX_URL?: string
  }
}

function configureCapWasmUrls(apiEndpoint: string): void {
  if (typeof window === 'undefined' || !apiEndpoint) {
    return
  }
  // 指向自托管的 Cap WASM 资源，避免 widget.js 回退拉取 cdn.jsdelivr.net
  window.CAP_CUSTOM_WASM_URL = `${apiEndpoint}/assets/cap_wasm_bg.wasm`
  window.CAP_CUSTOM_HASHWX_URL = `${apiEndpoint}/assets/hashwx.wasm`
}

function resolveDocumentCSPNonce(): string {
  if (typeof document === 'undefined') {
    return ''
  }
  const scripts = document.querySelectorAll('script')
  for (const el of scripts) {
    const nonce = (el.nonce || el.getAttribute('nonce') || '').trim()
    if (nonce) {
      return nonce
    }
  }
  return ''
}

function waitForCustomElement(): Promise<void> {
  if (typeof window === 'undefined' || !window.customElements) {
    return Promise.resolve()
  }
  if (window.customElements.get('cap-widget')) {
    return Promise.resolve()
  }
  return new Promise((resolve, reject) => {
    const timer = window.setTimeout(() => {
      reject(new Error('Timed out waiting for cap-widget custom element'))
    }, WIDGET_READY_TIMEOUT_MS)

    window.customElements
      .whenDefined('cap-widget')
      .then(() => {
        window.clearTimeout(timer)
        resolve()
      })
      .catch((err) => {
        window.clearTimeout(timer)
        reject(err)
      })
  })
}

function loadCapScriptShared(src: string): Promise<void> {
  if (!src) {
    return Promise.reject(new Error('Cap widget script URL is empty'))
  }

  // 透传当前页面 CSP nonce 给 Cap widget（用于其动态注入的 instrumentation script）
  const nonce = resolveDocumentCSPNonce()
  if (nonce && typeof window !== 'undefined') {
    window.CAP_SCRIPT_NONCE = nonce
  }

  if (typeof window !== 'undefined' && window.customElements?.get('cap-widget')) {
    return Promise.resolve()
  }

  const existingPending = pendingScriptLoads.get(src)
  if (existingPending && existingPending.script.isConnected) {
    return existingPending.promise
  }

  const finalize = (script: HTMLScriptElement): Promise<void> => {
    return waitForCustomElement()
      .then(() => {
        script.dataset.capLoaded = 'true'
      })
      .catch((err) => {
        delete script.dataset.capLoaded
        script.remove()
        throw err
      })
  }

  const existingScript = Array.from(document.querySelectorAll('script')).find(
    (el) => el.getAttribute('src') === src
  )

  let script: HTMLScriptElement
  let promise: Promise<void>

  if (existingScript) {
    script = existingScript
    if (script.dataset.capLoaded === 'true' || script.dataset.capLoadFired === 'true') {
      promise = finalize(script)
    } else {
      promise = new Promise<void>((resolve, reject) => {
        script.addEventListener(
          'load',
          () => {
            script.dataset.capLoadFired = 'true'
            finalize(script).then(resolve, reject)
          },
          { once: true }
        )
        script.addEventListener(
          'error',
          () => {
            script.remove()
            reject(new Error('Failed to load Cap widget script'))
          },
          { once: true }
        )
      })
    }
  } else {
    script = document.createElement('script')
    script.src = src
    script.async = true
    script.defer = true
    if (nonce) {
      script.nonce = nonce
    }
    promise = new Promise<void>((resolve, reject) => {
      script.addEventListener(
        'load',
        () => {
          script.dataset.capLoadFired = 'true'
          finalize(script).then(resolve, reject)
        },
        { once: true }
      )
      script.addEventListener(
        'error',
        () => {
          script.remove()
          reject(new Error('Failed to load Cap widget script'))
        },
        { once: true }
      )
    })
    document.head.appendChild(script)
  }

  const tracked = promise.finally(() => {
    const current = pendingScriptLoads.get(src)
    if (current && current.promise === tracked) {
      pendingScriptLoads.delete(src)
    }
  })

  pendingScriptLoads.set(src, { script, promise: tracked })
  return tracked
}
</script>

<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'

type CapWidgetElement = HTMLElement & {
  reset?: () => void
}

const props = defineProps<{
  apiEndpoint: string
  siteKey: string
}>()

const emit = defineEmits<{
  (e: 'verify', token: string): void
  (e: 'expire'): void
  (e: 'error'): void
}>()

const { t } = useI18n()
const loading = ref(true)
const loadError = ref(false)
const containerRef = ref<HTMLElement | null>(null)
const scriptLoaded = ref(false)
let widgetEl: CapWidgetElement | null = null
let resettingProgrammatically = false
let unmounted = false
let initSeq = 0

const normalizedEndpoint = computed(() => props.apiEndpoint.trim().replace(/\/+$/, ''))
const normalizedSiteKey = computed(() => props.siteKey.trim())

const scriptSrc = computed(() => {
  if (!normalizedEndpoint.value) return ''
  return `${normalizedEndpoint.value}/assets/widget.js`
})

const widgetApiEndpoint = computed(() => {
  if (!normalizedEndpoint.value || !normalizedSiteKey.value) return ''
  return `${normalizedEndpoint.value}/${encodeURIComponent(normalizedSiteKey.value)}/`
})

const handleSolve = (event: Event) => {
  const customEvent = event as CustomEvent<{ token?: string }>
  const token = customEvent.detail?.token?.trim()
  if (token) {
    emit('verify', token)
  }
}

const handleError = () => {
  emit('error')
}

const handleResetEvent = () => {
  if (resettingProgrammatically) {
    return
  }
  emit('expire')
}

const teardownWidget = () => {
  if (widgetEl) {
    widgetEl.removeEventListener('solve', handleSolve)
    widgetEl.removeEventListener('error', handleError)
    widgetEl.removeEventListener('reset', handleResetEvent)
    widgetEl = null
  }
  if (containerRef.value) {
    containerRef.value.innerHTML = ''
  }
}

const renderWidget = () => {
  if (!containerRef.value || !widgetApiEndpoint.value) {
    return
  }

  teardownWidget()

  const el = document.createElement('cap-widget') as CapWidgetElement
  el.setAttribute('data-cap-api-endpoint', widgetApiEndpoint.value)
  el.addEventListener('solve', handleSolve)
  el.addEventListener('error', handleError)
  el.addEventListener('reset', handleResetEvent)

  containerRef.value.appendChild(el)
  widgetEl = el
}

const initialize = async () => {
  const seq = ++initSeq
  if (!scriptSrc.value || !widgetApiEndpoint.value) {
    loading.value = false
    loadError.value = false
    return
  }

  loading.value = true
  loadError.value = false
  try {
    configureCapWasmUrls(normalizedEndpoint.value)
    await loadCapScriptShared(scriptSrc.value)
    if (!unmounted && seq === initSeq) {
      scriptLoaded.value = true
      loadError.value = false
      renderWidget()
    }
  } catch (error) {
    console.error('Failed to initialize Cap captcha:', error)
    if (!unmounted && seq === initSeq) {
      loadError.value = true
      emit('error')
    }
  } finally {
    if (!unmounted && seq === initSeq) {
      loading.value = false
    }
  }
}

const retryInitialize = () => {
  void initialize()
}

const reset = () => {
  if (!scriptLoaded.value || loadError.value) {
    void initialize()
    return
  }
  if (!widgetEl) {
    renderWidget()
    return
  }

  resettingProgrammatically = true
  try {
    if (typeof widgetEl.reset === 'function') {
      widgetEl.reset()
    } else {
      renderWidget()
    }
  } catch {
    renderWidget()
  } finally {
    resettingProgrammatically = false
  }
}

defineExpose({ reset })

onMounted(() => {
  void initialize()
})

onUnmounted(() => {
  unmounted = true
  teardownWidget()
})

watch(
  [normalizedEndpoint, normalizedSiteKey],
  ([nextEndpoint, nextSiteKey]) => {
    if (!nextEndpoint || !nextSiteKey) {
      teardownWidget()
      void initialize()
      return
    }
    void initialize()
  },
  { flush: 'post' }
)
</script>

<style scoped>
.cap-captcha-wrapper {
  width: 100%;
}

.cap-captcha-container {
  width: 100%;
  min-height: 58px;
}

.cap-captcha-retry-btn {
  display: flex;
  width: 100%;
  min-height: 44px;
  align-items: center;
  justify-content: center;
  border-radius: 0.5rem;
  border: 1px solid rgb(252 165 165);
  background-color: rgb(254 242 242);
  padding: 0.5rem 0.75rem;
  font-size: 0.875rem;
  font-weight: 500;
  color: rgb(185 28 28);
  transition: background-color 0.15s ease;
}

.cap-captcha-retry-btn:hover {
  background-color: rgb(254 226 226);
}

:root.dark .cap-captcha-retry-btn,
.dark .cap-captcha-retry-btn {
  border-color: rgb(153 27 27);
  background-color: rgb(127 29 29 / 0.25);
  color: rgb(252 165 165);
}

.cap-captcha-container :deep(cap-widget) {
  display: block;
  width: 100%;
  --cap-widget-width: 100%;
  --cap-border-radius: 0.5rem;
}

:root.dark .cap-captcha-container :deep(cap-widget),
.dark .cap-captcha-container :deep(cap-widget) {
  --cap-background: rgb(31 41 55);
  --cap-border-color: rgb(55 65 81);
  --cap-color: rgb(229 231 235);
}
</style>
