<script setup lang="ts">
import { ref, useId, watch } from 'vue'

import { helpAll } from '@/help'

// A row of a webGui form. Clicking the label opens its help, as everywhere
// there. The slot gives its field id to be the label's; plain is for a row
// whose field the label's click should leave alone, or that has none.
const { label = '', help = '', plain = false } = defineProps<{ label?: string; help?: string; plain?: boolean }>()
const id = useId()
const opened = ref(false)
watch(helpAll, () => (opened.value = false))
</script>

<template>
  <dl>
    <dt :class="{ 'has-help': help }" @click="opened = !opened">
      <span v-if="label && plain" :id="`${id}-label`">{{ label }}:</span>
      <label v-else-if="label" :for="id">{{ label }}:</label>
      <template v-else>&nbsp;</template>
    </dt>
    <dd><slot :id="id" :label="`${id}-label`" /></dd>
  </dl>
  <blockquote v-if="help && (opened || helpAll)" class="inline_help">
    <p>{{ help }}</p>
  </blockquote>
</template>
