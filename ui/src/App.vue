<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { RouterView, useRoute, useRouter } from 'vue-router'

import { link } from './api/client'
import { close, shown } from './dialogs'
import { subscribe } from './events'
import { followHelpButton } from './help'
import { NAME } from './product'
import { router as routes, tabs } from './router'
import { connect, error, loadAll, loaded, lost } from './store'

connect()
onMounted(() => {
  followHelpButton()
  subscribe()
})

const route = useRoute()
const router = useRouter()
// What is typed in a form stays under the message until the settings are back.
const hidden = computed(() => lost.value && route.name !== 'overview')
const isTab = computed(() => tabs.some((t) => t.name === route.name))
routes.afterEach(close)

// The webGui closes its own box with its own code, so the page only watches
// that its dialogs don't outlive the session.
watch(link, (now) => now === 'expired' && close())

// On a phone the tabs are wider than the screen.
const nav = ref<HTMLElement | null>(null)
watch(
  () => route.name,
  () => nav.value?.querySelector('[aria-selected=true]')?.scrollIntoView({ inline: 'nearest', block: 'nearest' }),
  { flush: 'post' },
)

const reload = () => location.reload()
</script>

<template>
  <div class="bkp page">
    <div v-if="link === 'expired'" class="banner" role="alert">
      <span><b>This page is out of date.</b> Your session has ended or the server has restarted. Load the page again to go on.</span>
      <input type="button" value="Reload" @click="reload" />
    </div>
    <div v-else-if="link === 'down'" class="banner" role="alert">
      <span
        ><b>The backup service isn't running.</b> Nothing is backed up until it is. Start it from the Terminal with
        <span class="mono">/usr/local/etc/rc.d/rc.{{ NAME }} restart</span>. If it stops again, Tools, System Log says
        why. Backups already made are not affected, and this page goes on by itself when the service is back.</span
      >
    </div>
    <div v-else-if="link === 'offline'" class="banner" role="alert">
      <span
        ><b>This server can't be reached.</b> What is shown here may be old. The page goes on by itself when the server
        answers again.</span
      >
    </div>
    <div v-else-if="error" class="banner" role="alert">
      <span>{{ error }}</span>
      <input type="button" value="Try Again" @click="loadAll" />
    </div>

    <nav v-if="isTab" ref="nav" class="tabs">
      <div class="tabs-container" role="tablist" aria-label="Page Tabs">
        <button
          v-for="t in tabs"
          :key="t.name"
          type="button"
          role="tab"
          :aria-selected="t.name === route.name"
          @click="router.push({ name: t.name })"
        >
          <span class="left inline-flex flex-row items-center gap-1"
            ><i :class="`fa fa-${t.icon} title`" aria-hidden="true" />{{ t.title }}</span
          >
        </button>
      </div>
    </nav>
    <section :class="{ 'tab-content': isTab }">
      <p v-if="loaded && hidden" class="lead">
        The settings can't be read, so there is nothing to show or change here.
        <RouterLink class="localURL" :to="{ name: 'overview' }">Overview</RouterLink> says what to do.
      </p>
      <div v-if="loaded" v-show="!hidden"><RouterView :key="route.path" /></div>
      <p v-else-if="link === 'up' && !error" class="lead">
        <i class="fa fa-circle-o-notch fa-spin" aria-hidden="true" /> Loading
      </p>
    </section>
  </div>

  <Teleport to="body">
    <div v-if="shown" class="bkp"><component :is="shown.is" v-bind="shown.props" :key="shown.key" /></div>
  </Teleport>
</template>
