import { createApp } from 'vue'

import { connectTo } from './api/client'
import App from './App.vue'
import { NAME } from './product'
import { router } from './router'
import './style.css'

function start() {
  const root = document.getElementById(NAME)
  if (!root) return
  connectTo(root.dataset.api ?? '', root.dataset.csrf ?? '')
  createApp(App).use(router).mount(root)
}

// Once a page is ready the webGui disables its Apply buttons and attaches its
// own handlers to its forms. The app comes after that.
if (window.jQuery) window.jQuery(start)
else start()
