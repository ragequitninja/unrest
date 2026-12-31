import { ref } from 'vue'

// helpAll follows the webGui's own Help button (F1), which opens every page's
// help at once.
export const helpAll = ref(false)

export function followHelpButton() {
  const button = document.querySelector('.nav-item.HelpButton')
  if (!button) return
  const read = () => (helpAll.value = button.classList.contains('active'))
  new MutationObserver(read).observe(button, { attributeFilter: ['class'] })
  read()
}
