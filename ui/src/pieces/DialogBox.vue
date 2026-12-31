<script setup lang="ts">
import { ref, useId } from 'vue'

import { close } from '@/dialogs'

import { useFocusTrap } from './focus'

// A larger dialog, in the looks of the webGui's jQuery UI ones.
defineProps<{ title: string }>()
const box = ref<HTMLElement | null>(null)
const id = useId()
useFocusTrap(box, close)
</script>

<template>
  <div class="ui-widget-overlay" />
  <div
    ref="box"
    class="ui-dialog ui-widget ui-widget-content ui-corner-all"
    role="dialog"
    aria-modal="true"
    :aria-labelledby="id"
    tabindex="-1"
  >
    <div class="ui-dialog-titlebar ui-widget-header ui-corner-all">
      <span :id="id" class="ui-dialog-title">{{ title }}</span>
      <a href="#" class="ui-close" role="button" aria-label="Close" @click.prevent="close"
        ><i class="fa fa-times" aria-hidden="true"
      /></a>
    </div>
    <div class="ui-dialog-content ui-widget-content"><slot /></div>
    <div class="ui-dialog-buttonpane ui-widget-content">
      <div class="ui-dialog-buttonset"><slot name="buttons" /></div>
    </div>
  </div>
</template>
