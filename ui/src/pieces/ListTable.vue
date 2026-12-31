<script setup lang="ts">
export interface Column {
  title: string
  width: string
  end?: boolean
}
defineProps<{ columns: Column[]; empty?: string }>()
</script>

<template>
  <div class="TableContainer">
    <table class="unraid">
      <thead>
        <tr>
          <td v-for="(c, i) in columns" :key="i" :style="{ width: c.width }" :class="{ end: c.end }">{{ c.title }}</td>
        </tr>
      </thead>
      <tbody>
        <slot />
        <tr v-if="empty">
          <td :colspan="columns.length" class="none">{{ empty }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>
