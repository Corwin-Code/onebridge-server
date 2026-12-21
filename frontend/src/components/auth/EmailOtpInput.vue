<script setup lang="ts">
import { nextTick, onMounted, ref } from 'vue'

const props = defineProps<{ label: string; disabled: boolean; invalid?: boolean }>()
const emit = defineEmits<{ complete: [code: string]; edit: [] }>()
const group = ref<HTMLElement>()
const size = 6
const digits = ref<string[]>(Array(size).fill(''))

function focus(index: number) {
  const input = group.value?.querySelectorAll('input')[index]
  input?.focus()
  input?.select()
}

function reset() {
  digits.value = Array(size).fill('')
  void nextTick(() => focus(0))
}

function insert(index: number, raw: string) {
  if (props.disabled) return
  const value = raw.replace(/\D/g, '').slice(0, size)
  if (!value) return
  // Browsers can autofill the entire code into any focused cell.
  const start = value.length === size ? 0 : index
  for (let i = 0; i < value.length && start + i < size; i++) {
    digits.value[start + i] = value[i]
  }
  emit('edit')
  const missing = digits.value.indexOf('')
  if (missing === -1) {
    emit('complete', digits.value.join(''))
    return
  }
  const next = start + value.length
  focus(next < size ? next : missing)
}

function onInput(index: number, event: Event) {
  const input = event.target as HTMLInputElement
  if (!input.value) {
    digits.value[index] = ''
    emit('edit')
  } else {
    insert(index, input.value)
  }
  // Discard rejected input even if the reactive value did not change.
  input.value = digits.value[index]
}

function backspace(index: number) {
  if (props.disabled) return
  const previous = Math.max(0, index - 1)
  digits.value[digits.value[index] ? index : previous] = ''
  emit('edit')
  focus(previous)
}

onMounted(() => focus(0))
defineExpose({ reset })
</script>

<template>
  <div ref="group" role="group" :aria-label="label" dir="ltr" class="grid grid-cols-6 gap-1.5 sm:gap-2">
    <input
      v-for="(digit, index) in digits"
      :key="index"
      type="text"
      inputmode="numeric"
      autocomplete="one-time-code"
      :aria-label="label + ' ' + (index + 1) + ' / ' + size"
      :aria-invalid="invalid || undefined"
      :value="digit"
      :disabled="disabled"
      class="input h-12 min-w-0 rounded-xl px-0 text-center font-mono text-xl font-semibold focus:border-[#0F766E] focus:ring-[#0F766E]/20 sm:h-14"
      :class="{ 'input-error': invalid }"
      @focus="($event.target as HTMLInputElement).select()"
      @click="($event.target as HTMLInputElement).select()"
      @input="onInput(index, $event)"
      @paste.prevent="insert(index, $event.clipboardData?.getData('text/plain') || '')"
      @keydown.backspace.prevent="backspace(index)"
      @keydown.left.prevent="focus(index - 1)"
      @keydown.right.prevent="focus(index + 1)"
    />
  </div>
</template>
