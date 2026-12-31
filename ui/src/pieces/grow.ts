import { computed, onUnmounted, ref, watch, type Ref } from 'vue'

const STEP = 200

// useGrowing shows a long list a part at a time: more of it once what end marks
// is about to scroll into view.
export function useGrowing<T>(all: () => T[]) {
  const count = ref(STEP)
  const end = ref<HTMLElement | null>(null)
  watch(all, () => (count.value = STEP))

  const observer = new IntersectionObserver(
    (seen) => {
      if (!seen.some((e) => e.isIntersecting) || !end.value) return
      count.value += STEP
      // Observed anew, or one still in view after growing says nothing.
      observer.unobserve(end.value)
      observer.observe(end.value)
    },
    { rootMargin: '600px' },
  )
  watch(end, (now, before) => {
    if (before) observer.unobserve(before)
    if (now) observer.observe(now)
  })
  onUnmounted(() => observer.disconnect())

  const shown = computed(() => all().slice(0, count.value))
  const more = computed(() => all().length > count.value)
  return { shown, more, end: end as Ref<HTMLElement | null> }
}
