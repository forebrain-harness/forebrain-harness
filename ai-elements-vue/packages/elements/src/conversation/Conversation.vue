<script lang="ts">
// The scroll context this component provides (plan 548): `vue-stick-to-bottom`
// is a dependency of this package, not of the apps that reuse the thread, so
// the overlay's own components (the session anchors) reach the same context
// through this re-export instead of a second one.
export { useStickToBottomContext } from 'vue-stick-to-bottom'
</script>

<script setup lang="ts">
import type { HTMLAttributes } from 'vue'
import { cn } from '@repo/shadcn-vue/lib/utils'
import { reactiveOmit } from '@vueuse/core'
import { StickToBottom } from 'vue-stick-to-bottom'

interface Props {
  ariaLabel?: string
  class?: HTMLAttributes['class']
  initial?: boolean | 'instant' | { damping?: number, stiffness?: number, mass?: number }
  resize?: 'instant' | { damping?: number, stiffness?: number, mass?: number }
  damping?: number
  stiffness?: number
  mass?: number
  anchor?: 'auto' | 'none'
}

const props = withDefaults(defineProps<Props>(), {
  // No English fallback: the surface names its own transcript, in the language
  // the reader is reading (the app passes chat.threadAria).
  ariaLabel: undefined,
  initial: true,
  damping: 0.7,
  stiffness: 0.05,
  mass: 1.25,
  anchor: 'none',
})
const delegatedProps = reactiveOmit(props, 'class')
</script>

<template>
  <StickToBottom
    v-bind="delegatedProps"
    :class="cn('relative flex-1 overflow-y-hidden', props.class)"
    role="log"
  >
    <slot />
    <template #overlay>
      <slot name="overlay" />
    </template>
  </StickToBottom>
</template>
