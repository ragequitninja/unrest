<script setup lang="ts">
import { computed, ref } from 'vue'

import { iconUrl } from '@/api/client'
import { appOf } from '@/store'

// An app's icon, or its first letter on a colour of its own.
const { id, name } = defineProps<{ id: string; name: string }>()
const broken = ref(false)
const hue = computed(() => [...name].reduce((h, c) => (h * 31 + c.charCodeAt(0)) % 360, 7))
</script>

<template>
  <img v-if="appOf(id)?.icon && !broken" class="tile" :src="iconUrl(id)" alt="" loading="lazy" @error="broken = true" />
  <span v-else class="tile" :style="{ background: `hsl(${hue} 60% 38%)` }" aria-hidden="true">{{
    name.charAt(0).toUpperCase()
  }}</span>
</template>
