<template>
  <!-- The prototype's .al-run (:399): one vertical line a turn's action cards
       hang on, each card's node saying what it is. The library's
       ChainOfThought supplies the per-step line; this wrapper makes those
       lines one — every step's line runs on through the gap below it, so the
       line runs from the first node to the last card's bottom. -->
  <ChainOfThought class="activity-line">
    <slot />
  </ChainOfThought>
</template>

<script setup lang="ts">
/**
 * The activity line (owner 2026-10-25): a turn's action cards — the agent's
 * words, its thinking, its calls — hang on one vertical line, 28px in from
 * the left, each on a node. It is the library's ChainOfThought laid out to
 * the prototype's .al-run: a grid with a 10px gap, no max width, the line in
 * the app's hairline colour at 1.5px through the nodes' centres (x=8px).
 */
import { ChainOfThought } from '@repo/elements/chain-of-thought'
</script>

<style scoped>
/* Overrides ChainOfThought's own `max-w-prose space-y-4`: the line is a grid
   (the prototype's .al-run), so the gap belongs to the grid, not to margins. */
.activity-line {
  position: relative;
  display: grid;
  gap: 10px;
  min-width: 0;
  max-width: none;
}

/* The library's space-y-4 would add a second margin between steps on top of
   the grid's 10px gap. */
.activity-line :deep(.activity-step) {
  margin-block: 0;
}

/* The line itself: the app's hairline at the prototype's 1.5px, at x=8px —
   the centre of the 16px node column (the icon column is full-height, so
   top-7 of the library's default — measured for a 28px icon — is reset to the
   node's centre). The fixed x keeps the line straight even when a step's icon
   is wider, like a peer mark. */
.activity-line :deep([data-slot='chain-of-thought-line']) {
  top: 8px;
  left: 8px;
  width: 1.5px;
  margin-left: -0.75px;
  background: var(--forebrain-divider);
}

/* A card-less step (a settled approval) has no node to hide the line's start:
   its own line begins at the top of the step so the previous step's line
   reaches it without a gap. */
.activity-line :deep(.activity-step--none [data-slot='chain-of-thought-line']) {
  top: 0;
}

/* Every step but the last reaches its line across the 10px grid gap and the
   next node's 2px top margin (plus 2px behind the node, which paints above
   the line), so the whole run is one line. The last step's line stops at its
   own bottom — nothing follows it. */
.activity-line :deep(.activity-step:not(:last-child) [data-slot='chain-of-thought-line']) {
  bottom: -14px;
}
</style>
