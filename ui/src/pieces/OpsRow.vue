<template>
  <tr>
    <td><slot name="state" /></td>
    <td><span v-if="$slots.buttons" class="buttons-spaced"><slot name="buttons" /></span></td>
    <td><slot /></td>
  </tr>
</template>
