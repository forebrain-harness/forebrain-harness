<template>
  <!-- The compact activity line (owner 2026-12-22): one vertical line a turn's
       action cards hang on, each card's node saying what it is. The library's
       ChainOfThought supplies the per-step line; this wrapper makes those
       lines one — every step's line runs on to the next node, so the run is a
       single line with no blank rows between steps. -->
  <ChainOfThought class="activity-line">
    <slot />
  </ChainOfThought>
</template>

<script setup lang="ts">
/**
 * The activity line (owner 2026-10-25, compacted 2026-12-22): a turn's action
 * cards — the agent's words, its thinking, its calls — hang on one vertical
 * line, 22px in from the left, each on a node. It is the library's
 * ChainOfThought laid out as a grid with no gap, no max width, and the line in
 * the app's hairline colour at 1px through the nodes' centres (x=7px, the
 * centre of the 14px node column).
 */
import { ChainOfThought } from '@repo/elements/chain-of-thought'
</script>

<style scoped>
/* Overrides ChainOfThought's own `max-w-prose space-y-4`: the line is a grid,
   so spacing belongs to the grid, not to margins. No gap between steps: the
   22px rows sit right on top of one another (owner 2026-12-22). */
.activity-line {
  position: relative;
  display: grid;
  gap: 0;
  min-width: 0;
  max-width: none;
}

/* The library's space-y-4 would add a margin between steps on top of the
   grid. */
.activity-line :deep(.activity-step) {
  margin-block: 0;
}

/* The line itself: the app's hairline at 1px, at x=7px — the centre of the
   14px node column. The icon column is full-height (stretched to the step), so
   the line runs from the node's top down the whole step; the node's own
   surface patch hides the part behind it. The fixed x keeps the line straight
   even when a step's icon is wider, like a peer mark. */
.activity-line :deep([data-slot='chain-of-thought-line']) {
  top: 2px;
  left: 7px;
  width: 1px;
  margin-left: -0.5px;
  background: var(--forebrain-divider);
}

/* A card-less step (a settled approval) has no node to hide the line's start:
   its own line begins at the top of the step so the previous step's line
   reaches it without a gap. */
.activity-line :deep(.activity-step--none [data-slot='chain-of-thought-line']) {
  top: 0;
}

/* Every step but the last reaches its line across the 4px between this step's
   bottom and the next step's node top, so the whole run is one line. */
.activity-line :deep(.activity-step:not(:last-child) [data-slot='chain-of-thought-line']) {
  bottom: -4px;
}

/* The last step ends the line at its own node: the line stops 11px above the
   step's bottom — the centre of a 22px row (masked by its node, so no stub is
   left below it), and still beside an opened card whose panel makes the step
   taller. */
.activity-line :deep(.activity-step:last-child:not(.activity-step--none) [data-slot='chain-of-thought-line']) {
  bottom: 11px;
}
</style>
