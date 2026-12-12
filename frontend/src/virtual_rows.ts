import { computed, nextTick, ref, watch, type Ref } from 'vue'

interface RowOptions {
  size: number
  gap?: number
  measure?: boolean
  pinned?: () => string | undefined
}

// The application's main element owns scrolling; virtual lists do not add a
// nested vertical scrollbar. Offsets include the gap after each row.
export function useVirtualRows(host: Ref<HTMLElement | undefined>, keys: () => readonly string[], options: RowOptions) {
  const gap = options.gap ?? 0
  const overscan = 480
  const heights = new Map<string, number>()
  const revision = ref(0)
  const top = ref(0)
  const viewport = ref(800)
  const focus = ref<string>()
  const layout = computed(() => {
    revision.value
    const ids = keys()
    const indices = new Map<string, number>()
    const offsets = [0]
    for (const [index, key] of ids.entries()) {
      indices.set(key, index)
      offsets.push(offsets[index] + (heights.get(key) ?? options.size) + gap)
    }
    if (heights.size > indices.size) {
      for (const key of heights.keys()) {
        if (!indices.has(key)) heights.delete(key)
      }
    }
    return { ids, indices, offsets }
  })

  function rowAt(offsets: number[], position: number) {
    let low = 0, high = Math.max(0, offsets.length - 2)
    while (low < high) {
      const mid = Math.floor((low + high + 1) / 2)
      if (offsets[mid] <= position) low = mid
      else high = mid - 1
    }
    return low
  }

  const total = computed(() => Math.max(0, layout.value.offsets.at(-1)! - gap))
  const rows = computed(() => {
    const { ids, indices, offsets } = layout.value
    if (!ids.length) return []
    const first = rowAt(offsets, top.value - overscan)
    const last = rowAt(offsets, Math.max(0, top.value + viewport.value + overscan))
    const visible = new Set<number>()
    for (let index = first; index <= last; index++) visible.add(index)
    for (const key of [focus.value, options.pinned?.()]) {
      const index = key === undefined ? undefined : indices.get(key)
      if (index !== undefined) visible.add(index)
    }
    return [...visible].sort((a, b) => a - b).map(index => ({
      key: ids[index], index, top: offsets[index], size: offsets[index + 1] - offsets[index] - gap,
    }))
  })

  watch(host, (element, _previous, onCleanup) => {
    const scroller = element?.closest('main')
    if (!element || !scroller) return
    let frame = 0
    let width = element.clientWidth
    let disposed = false
    const relativeTop = () => scroller.getBoundingClientRect().top + scroller.clientTop - element.getBoundingClientRect().top
    function refresh() {
      frame = 0
      top.value = relativeTop()
      viewport.value = scroller!.clientHeight
      const current = document.activeElement?.closest<HTMLElement>('[data-virtual-row]')
      focus.value = current && element!.contains(current) ? current.dataset.virtualRow : undefined
    }
    const schedule = () => { if (!frame) frame = requestAnimationFrame(refresh) }
    const observer = new ResizeObserver(entries => {
      if (options.measure) {
        const old = layout.value
        const position = relativeTop()
        const anchor = rowAt(old.offsets, position)
        const atBottom = scroller.scrollHeight - scroller.clientHeight - scroller.scrollTop < 3
        let changed = false
        if (width !== element.clientWidth) {
          width = element.clientWidth
          changed = heights.size > 0
          heights.clear()
        }
        for (const entry of entries) {
          const row = entry.target as HTMLElement
          const key = row.dataset.virtualRow
          if (key === undefined || row.parentElement !== element || !old.indices.has(key)) continue
          const height = Math.ceil(entry.borderBoxSize?.[0]?.blockSize ?? row.getBoundingClientRect().height)
          if (height > 0 && heights.get(key) !== height) {
            heights.set(key, height)
            changed = true
          }
        }
        if (changed) {
          revision.value++
          const delta = layout.value.offsets[anchor] - old.offsets[anchor]
          void nextTick(() => {
            if (disposed) return
            if (atBottom && position > 0) scroller.scrollTop = scroller.scrollHeight
            else if (delta && position > 0) scroller.scrollTop += delta
            schedule()
          })
        }
      }
      schedule()
    })
    observer.observe(scroller)
    observer.observe(element)
    if (element.parentElement) observer.observe(element.parentElement)
    function observeRows(nodes: Iterable<Node>, remove = false) {
      for (const node of nodes) {
        if (!(node instanceof HTMLElement) || node.dataset.virtualRow === undefined) continue
        if (remove) observer.unobserve(node)
        else observer.observe(node)
      }
    }
    const mutation = options.measure ? new MutationObserver(changes => {
      for (const change of changes) {
        observeRows(change.removedNodes, true)
        observeRows(change.addedNodes)
      }
    }) : undefined
    if (mutation) {
      observeRows(element.children)
      mutation.observe(element, { childList: true })
    }
    scroller.addEventListener('scroll', schedule, { passive: true })
    element.addEventListener('focusin', schedule)
    element.addEventListener('focusout', schedule)
    refresh()
    onCleanup(() => {
      disposed = true
      cancelAnimationFrame(frame)
      observer.disconnect()
      mutation?.disconnect()
      scroller.removeEventListener('scroll', schedule)
      element.removeEventListener('focusin', schedule)
      element.removeEventListener('focusout', schedule)
    })
  }, { flush: 'post' })

  return { rows, total }
}
