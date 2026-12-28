import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import CapCaptchaWidget from '../CapCaptchaWidget.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key })
}))

const scriptSrc = 'https://cap.example.com/assets/widget.js'
let wrapper: VueWrapper | undefined

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  delete window.CAP_SCRIPT_NONCE
  delete window.CAP_CUSTOM_WASM_URL
  delete window.CAP_CUSTOM_HASHWX_URL
  document.querySelectorAll('script[src*="cap.example.com"], script[data-test-nonce]').forEach((el) =>
    el.remove()
  )
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('CapCaptchaWidget', () => {
  it('loads widget script from the configured Cap instance and forwards solve events', async () => {
    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    vi.spyOn(window.customElements, 'whenDefined').mockResolvedValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com/',
        siteKey: 'site-abc'
      }
    })

    expect(wrapper.get('[role="status"]').text()).toBe('auth.captchaLoading')
    expect(window.CAP_CUSTOM_WASM_URL).toBe('https://cap.example.com/assets/cap_wasm_bg.wasm')
    expect(window.CAP_CUSTOM_HASHWX_URL).toBe('https://cap.example.com/assets/hashwx.wasm')
    const script = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(script).not.toBeNull()

    script!.dispatchEvent(new Event('load'))
    await flushPromises()

    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    const widget = wrapper.element.querySelector('cap-widget')
    expect(widget).not.toBeNull()
    expect(widget!.getAttribute('data-cap-api-endpoint')).toBe(
      'https://cap.example.com/site-abc/'
    )

    widget!.dispatchEvent(new CustomEvent('solve', { detail: { token: 'cap-token-123' } }))
    expect(wrapper.emitted('verify')).toEqual([['cap-token-123']])

    widget!.dispatchEvent(new Event('reset'))
    expect(wrapper.emitted('expire')).toEqual([[]])
  })

  it('calls widget reset programmatically without emitting expire', async () => {
    vi.spyOn(window.customElements, 'get').mockReturnValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })
    await flushPromises()

    const widget = wrapper.element.querySelector('cap-widget') as HTMLElement & {
      reset?: () => void
    }
    const resetSpy = vi.fn(() => {
      widget.dispatchEvent(new Event('reset'))
    })
    widget.reset = resetSpy

    ;(wrapper.vm as unknown as { reset: () => void }).reset()
    expect(resetSpy).toHaveBeenCalledOnce()
    expect(wrapper.emitted('expire')).toBeUndefined()
  })

  it('shows retry button on script load failure and recovers in place when clicked', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    vi.spyOn(window.customElements, 'whenDefined').mockResolvedValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })

    const firstScript = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(firstScript).not.toBeNull()
    firstScript!.dispatchEvent(new Event('error'))
    await flushPromises()

    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.emitted('error')).toEqual([[]])
    expect(document.querySelector(`script[src="${scriptSrc}"]`)).toBeNull()

    const retryBtn = wrapper.get('[data-testid="cap-captcha-retry"]')
    await retryBtn.trigger('click')

    const retryScript = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(retryScript).not.toBeNull()
    retryScript!.dispatchEvent(new Event('load'))
    await flushPromises()

    expect(wrapper.find('[data-testid="cap-captcha-retry"]').exists()).toBe(false)
    expect(wrapper.element.querySelector('cap-widget')).not.toBeNull()
  })

  it('removes failed script tag when custom element registration times out so remount downloads fresh script', async () => {
    vi.useFakeTimers()
    vi.spyOn(console, 'error').mockImplementation(() => {})
    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    const whenDefinedSpy = vi
      .spyOn(window.customElements, 'whenDefined')
      .mockReturnValue(new Promise(() => {}))

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })

    const firstScript = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(firstScript).not.toBeNull()
    firstScript!.dispatchEvent(new Event('load'))

    await vi.advanceTimersByTimeAsync(10_000)
    await flushPromises()

    expect(wrapper.emitted('error')).toEqual([[]])
    expect(document.querySelector(`script[src="${scriptSrc}"]`)).toBeNull()

    wrapper.unmount()
    whenDefinedSpy.mockResolvedValue(HTMLElement as unknown as CustomElementConstructor)

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })

    const secondScript = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(secondScript).not.toBeNull()
    secondScript!.dispatchEvent(new Event('load'))
    await flushPromises()

    expect(wrapper.element.querySelector('cap-widget')).not.toBeNull()
  })

  it('does not render or load script when endpoint or site key is missing', async () => {
    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: '',
        siteKey: 'site-abc'
      }
    })
    await flushPromises()

    expect(wrapper.find('.cap-captcha-wrapper').exists()).toBe(false)
    expect(document.querySelector('script[src*="/assets/widget.js"]')).toBeNull()
    expect(window.CAP_CUSTOM_WASM_URL).toBeUndefined()
    expect(window.CAP_CUSTOM_HASHWX_URL).toBeUndefined()
  })

  it('deduplicates concurrent loads after script load fired while custom element registration is pending', async () => {
    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    let resolveDefined!: () => void
    vi.spyOn(window.customElements, 'whenDefined').mockImplementation(
      () =>
        new Promise((resolve) => {
          resolveDefined = () => resolve(HTMLElement as unknown as CustomElementConstructor)
        })
    )

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })

    const script = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(script).not.toBeNull()
    script!.dispatchEvent(new Event('load'))

    // Re-enter loadScript while whenDefined is still pending (e.g. reset or second mount).
    ;(wrapper.vm as unknown as { reset: () => void }).reset()

    resolveDefined()
    await flushPromises()

    expect(wrapper.find('[role="status"]').exists()).toBe(false)
    expect(wrapper.element.querySelector('cap-widget')).not.toBeNull()
  })

  it('propagates document CSP nonce to window.CAP_SCRIPT_NONCE and the injected script tag', async () => {
    const nonceScript = document.createElement('script')
    nonceScript.setAttribute('data-test-nonce', '1')
    nonceScript.nonce = 'test-csp-nonce-123'
    document.head.appendChild(nonceScript)

    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    vi.spyOn(window.customElements, 'whenDefined').mockResolvedValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com',
        siteKey: 'site-abc'
      }
    })

    const script = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    expect(script).not.toBeNull()
    expect(window.CAP_SCRIPT_NONCE).toBe('test-csp-nonce-123')
    expect(script!.nonce).toBe('test-csp-nonce-123')

    script!.dispatchEvent(new Event('load'))
    await flushPromises()
    expect(wrapper.element.querySelector('cap-widget')).not.toBeNull()
  })

  it('sets self-hosted WASM globals before injecting widget.js and updates them when apiEndpoint changes', async () => {
    vi.spyOn(window.customElements, 'get').mockReturnValue(undefined)
    vi.spyOn(window.customElements, 'whenDefined').mockResolvedValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    const observedGlobalsAtAppend: Array<{ wasm?: string; hashwx?: string }> = []
    const origAppendChild = document.head.appendChild.bind(document.head)
    vi.spyOn(document.head, 'appendChild').mockImplementation(((node: Node) => {
      if (node instanceof HTMLScriptElement && node.src.endsWith('/assets/widget.js')) {
        observedGlobalsAtAppend.push({
          wasm: window.CAP_CUSTOM_WASM_URL,
          hashwx: window.CAP_CUSTOM_HASHWX_URL
        })
      }
      return origAppendChild(node)
    }) as typeof document.head.appendChild)

    wrapper = mount(CapCaptchaWidget, {
      props: {
        apiEndpoint: 'https://cap.example.com///',
        siteKey: 'site-abc'
      }
    })

    expect(observedGlobalsAtAppend).toEqual([
      {
        wasm: 'https://cap.example.com/assets/cap_wasm_bg.wasm',
        hashwx: 'https://cap.example.com/assets/hashwx.wasm'
      }
    ])

    const script = document.querySelector<HTMLScriptElement>(`script[src="${scriptSrc}"]`)
    script!.dispatchEvent(new Event('load'))
    await flushPromises()

    vi.spyOn(window.customElements, 'get').mockReturnValue(
      HTMLElement as unknown as CustomElementConstructor
    )

    await wrapper.setProps({ apiEndpoint: 'https://cap-alt.example.com/' })
    await flushPromises()

    expect(window.CAP_CUSTOM_WASM_URL).toBe('https://cap-alt.example.com/assets/cap_wasm_bg.wasm')
    expect(window.CAP_CUSTOM_HASHWX_URL).toBe('https://cap-alt.example.com/assets/hashwx.wasm')
  })
})
