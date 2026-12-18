import '@testing-library/jest-dom/vitest'
import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it } from 'vitest'
import { useLiveView } from './useLiveView'

class FakeES {
  static instances: FakeES[] = []
  onopen: ((ev: Event) => void) | null = null
  onmessage: ((ev: MessageEvent) => void) | null = null
  onerror: ((ev: Event) => void) | null = null
  constructor(public url: string) {
    FakeES.instances.push(this)
  }
  addEventListener() {}
  close() {}
}

function Probe({ load }: { load: (signal: AbortSignal) => Promise<number> }) {
  const v = useLiveView(load, [], {
    eventSourceFactory: (u) => new FakeES(u) as unknown as EventSource,
  })
  return <p>value:{v.data ?? 'none'}</p>
}

afterEach(() => {
  FakeES.instances = []
})

describe('useLiveView', () => {
  it('lets slow in-flight loads finish under sustained events and renders the latest data', async () => {
    let calls = 0
    let aborted = 0
    // Each load takes 250ms and rejects if aborted; the counter changes on every call.
    const load = (signal: AbortSignal) => {
      calls++
      const n = calls
      return new Promise<number>((resolve, reject) => {
        const t = setTimeout(() => resolve(n), 250)
        signal.addEventListener('abort', () => {
          aborted++
          clearTimeout(t)
          reject(new DOMException('aborted', 'AbortError'))
        })
      })
    }
    render(<Probe load={load} />)
    // Initial load pending; a steady stream of events every 50ms for ~1s.
    const es = FakeES.instances[0]
    const pump = setInterval(() => es.onmessage?.(new MessageEvent('message', { data: '{}' })), 50)
    await act(() => new Promise((r) => setTimeout(r, 1000)))
    clearInterval(pump)
    // Under sustained traffic the first load must not be cancelled: it completes and renders.
    await waitFor(() => expect(screen.getByText(/value:\d+/)).toBeInTheDocument(), {
      timeout: 2000,
    })
    expect(aborted).toBe(0)
    expect(calls).toBeGreaterThan(1)
    await waitFor(() => expect(screen.getByText(`value:${calls}`)).toBeInTheDocument(), {
      timeout: 2000,
    })
  })
})
