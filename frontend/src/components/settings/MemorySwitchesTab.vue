<template>
  <!-- Memory (plan 191 §0.16, §4.3): one switch drawn in the group-title type
       with its own explanation, and the three groups that follow it only while
       it is on — following the form's value, not the stored one. Resetting is
       the memories page's, not this tab's. -->
  <SettingsTabForm :tab="tab" :form="form" />
</template>

<script setup lang="ts">
/**
 * The memory tab. Everything it draws — the switch, the models, the search
 * budgets, the session handling — comes from the schema's `memory` groups (the
 * switch being the one global runtime flag memory has, plan 205 §3.1). The
 * reset action lives on the memories page, never here.
 */
import SettingsTabForm from '@/components/settings/form/SettingsTabForm.vue'
import type { useSettingsForm } from '@/components/settings/form/useSettingsForm'

defineProps<{
  tab: string
  form: ReturnType<typeof useSettingsForm>
}>()
</script>
